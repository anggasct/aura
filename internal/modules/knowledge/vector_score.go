package knowledge

import (
	"context"
	"math"
	"slices"

	"golang.org/x/sync/errgroup"

	"github.com/anggasct/aura/internal/platform/embedding"
)

const defaultMinVectorCosine = float32(0.25)

type scoredRow struct {
	score float32
	rowID int64
	entry int
	row   int
}

func betterRow(a, b *scoredRow) bool {
	return a.score > b.score || a.score == b.score && a.rowID < b.rowID
}

type topRows struct {
	limit int
	items []scoredRow
}

func (t *topRows) offer(candidate *scoredRow) {
	if len(t.items) == t.limit && !betterRow(candidate, &t.items[len(t.items)-1]) {
		return
	}
	at, _ := slices.BinarySearchFunc(t.items, *candidate, func(existing, target scoredRow) int {
		switch {
		case betterRow(&existing, &target):
			return -1
		case betterRow(&target, &existing):
			return 1
		default:
			return 0
		}
	})
	if len(t.items) < t.limit {
		t.items = append(t.items, scoredRow{})
	}
	copy(t.items[at+1:], t.items[at:len(t.items)-1])
	t.items[at] = *candidate
}

func dot(a, b []float32) float32 {
	return embedding.Dot(a, b)
}

type scoreTask struct {
	entry, from, to int
}

func scoreEntries(ctx context.Context, entries []*vectorEntry, query []float32, depth int, allowedRows map[int64]struct{}, minCosine float32) ([]scoredRow, error) {
	dimensions := len(query)
	if minCosine <= 0 {
		minCosine = defaultMinVectorCosine
	}
	var tasks []scoreTask
	for i, entry := range entries {
		rows := len(entry.rowIDs)
		shard := max((rows+scoreWorkers-1)/scoreWorkers, 1)
		for from := 0; from < rows; from += shard {
			tasks = append(tasks, scoreTask{entry: i, from: from, to: min(from+shard, rows)})
		}
	}
	results := make([]topRows, len(tasks))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(scoreWorkers)
	for n, task := range tasks {
		group.Go(func() error {
			entry := entries[task.entry]
			top := topRows{limit: depth, items: make([]scoredRow, 0, depth)}
			for row := task.from; row < task.to; row++ {
				if (row-task.from)%scoreCancelRows == 0 {
					if err := groupCtx.Err(); err != nil {
						return err
					}
				}
				if allowedRows != nil {
					if _, ok := allowedRows[entry.rowIDs[row]]; !ok {
						continue
					}
				}
				score := embedding.Dot(query, entry.values[row*dimensions:(row+1)*dimensions])
				if score < minCosine || math.IsNaN(float64(score)) || math.IsInf(float64(score), 0) {
					continue
				}
				candidate := scoredRow{score: score, rowID: entry.rowIDs[row], entry: task.entry, row: row}
				top.offer(&candidate)
			}
			results[n] = top
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	merged := topRows{limit: depth, items: make([]scoredRow, 0, depth)}
	for n := range results {
		for i := range results[n].items {
			merged.offer(&results[n].items[i])
		}
	}
	return merged.items, nil
}

type memoryView struct {
	index   *MemoryIndex
	entries []*vectorEntry
}

var _ FilteredVectorView = (*memoryView)(nil)

func (v *memoryView) Len() int { return len(v.entries) }

func (v *memoryView) collections() []string {
	cols := make([]string, 0, len(v.entries))
	for _, entry := range v.entries {
		cols = append(cols, entry.collection)
	}
	return cols
}

func (v *memoryView) HasMatchingRows(ctx context.Context, labelPrefix string) (bool, error) {
	if len(v.entries) == 0 {
		return false, nil
	}
	if labelPrefix == "" {
		return true, nil
	}
	fr, ok := v.index.reader.(FilteredVectorReader)
	if !ok {
		return true, nil
	}
	allowed, err := fr.MatchingRowIDs(ctx, v.collections(), labelPrefix)
	if err != nil {
		return false, err
	}
	if len(allowed) == 0 {
		return false, nil
	}
	for _, entry := range v.entries {
		for _, rowID := range entry.rowIDs {
			if _, match := allowed[rowID]; match {
				return true, nil
			}
		}
	}
	return false, nil
}

func (v *memoryView) Search(ctx context.Context, query []float32, depth int) ([]Hit, error) {
	return v.searchWithAllowed(ctx, query, depth, nil)
}

func (v *memoryView) SearchFiltered(ctx context.Context, query []float32, depth int, labelPrefix string) ([]Hit, error) {
	if labelPrefix == "" {
		return v.Search(ctx, query, depth)
	}
	if len(query) != v.index.dimensions || depth <= 0 || depth > SearchDepth {
		return nil, Errorf(ErrorCodeInvalidArgument, "vector query needs %d dimensions and a depth between 1 and %d", v.index.dimensions, SearchDepth)
	}
	var allowed map[int64]struct{}
	if fr, ok := v.index.reader.(FilteredVectorReader); ok {
		var err error
		allowed, err = fr.MatchingRowIDs(ctx, v.collections(), labelPrefix)
		if err != nil {
			return nil, err
		}
		if len(allowed) == 0 {
			return nil, nil
		}
	}
	return v.searchWithAllowed(ctx, query, depth, allowed)
}

func (v *memoryView) searchWithAllowed(ctx context.Context, query []float32, depth int, allowed map[int64]struct{}) ([]Hit, error) {
	if len(query) != v.index.dimensions || depth <= 0 || depth > SearchDepth {
		return nil, Errorf(ErrorCodeInvalidArgument, "vector query needs %d dimensions and a depth between 1 and %d", v.index.dimensions, SearchDepth)
	}
	rows, err := scoreEntries(ctx, v.entries, query, depth, allowed, v.index.minCosine)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	rowIDs := make([]int64, len(rows))
	for i := range rows {
		rowIDs[i] = rows[i].rowID
	}
	chunks, err := v.index.reader.Chunks(ctx, rowIDs)
	if err != nil {
		return nil, err
	}
	byRow := make(map[int64]*VectorChunk, len(chunks))
	for i := range chunks {
		byRow[chunks[i].RowID] = &chunks[i]
	}
	hits := make([]Hit, 0, len(rows))
	for i := range rows {
		entry := v.entries[rows[i].entry]
		chunk := byRow[rows[i].rowID]
		if chunk == nil || chunk.Hit.Collection != entry.collection || chunk.SHA256 != entry.digests[rows[i].row] {
			continue
		}
		hit := chunk.Hit
		hit.Score = float64(rows[i].score)
		hits = append(hits, hit)
	}
	return hits, nil
}
