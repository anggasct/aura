package canvas

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/encoding/charmap"
)

func NeutralizeCSVCell(cell string) string {
	if cell == "" {
		return ""
	}
	first, _ := utf8.DecodeRuneInString(cell)
	if isFormulaLeadRune(first) {
		return "'" + cell
	}
	trimmed := strings.TrimLeftFunc(cell, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	if trimmed != "" {
		lead, _ := utf8.DecodeRuneInString(trimmed)
		if isFormulaLeadRune(lead) {
			return "'" + cell
		}
	}
	return cell
}

func isFormulaLeadRune(r rune) bool {
	switch r {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

func sanitizeExportFilename(title, ext string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(title) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(unicode.ToLower(r))
		} else if r == ' ' {
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	base := strings.Trim(b.String(), "-_")
	if base == "" {
		base = "saved-view"
	}
	return base + "." + ext
}

func ExportSavedView(detail *SavedViewDetail, format string) (data []byte, contentType, filename string, err error) {
	if detail == nil {
		return nil, "", "", errorf(ErrorCodeInvalidArgument, "saved view detail must not be nil")
	}
	if detail.View.SchemaVersion == SchemaVersionMCPApp {
		return nil, "", "", errorf(ErrorCodeExportUnsupported, "export is not supported for app views")
	}
	bp, err := ParseA2UIBlueprint(detail.Blueprint)
	if err != nil {
		return nil, "", "", wrapError(ErrorCodeViewInvalidSpec, "parse saved view blueprint for export", err)
	}

	switch strings.ToLower(strings.TrimSpace(format)) {
	case "csv":
		out, cErr := exportBlueprintCSV(&detail.View, &bp)
		if cErr != nil {
			return nil, "", "", cErr
		}
		return out, "text/csv; charset=utf-8", sanitizeExportFilename(detail.View.Title, "csv"), nil
	case "png":
		out, pErr := exportBlueprintPNG(&detail.View, &bp)
		if pErr != nil {
			return nil, "", "", pErr
		}
		return out, "image/png", sanitizeExportFilename(detail.View.Title, "png"), nil
	case "pdf":
		out := exportBlueprintPDF(&detail.View, &bp)
		return out, "application/pdf", sanitizeExportFilename(detail.View.Title, "pdf"), nil
	default:
		return nil, "", "", errorf(ErrorCodeInvalidArgument, "export format must be csv, png, or pdf")
	}
}

func exportBlueprintCSV(view *SavedViewSummary, bp *A2UIBlueprint) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	wroteTable := false

	var walk func(node *A2UINode) error
	walk = func(node *A2UINode) error {
		if node == nil {
			return nil
		}
		switch node.Type {
		case A2UINodeTable:
			wroteTable = true
			hdr := make([]string, len(node.Headers))
			for i, h := range node.Headers {
				hdr[i] = NeutralizeCSVCell(h)
			}
			if err := w.Write(hdr); err != nil {
				return err
			}
			for _, row := range node.Rows {
				cells := make([]string, len(node.Headers))
				for i := range node.Headers {
					if i < len(row) {
						cells[i] = NeutralizeCSVCell(row[i])
					}
				}
				if err := w.Write(cells); err != nil {
					return err
				}
			}
		case A2UINodeChart:
			wroteTable = true
			if err := w.Write([]string{"Series", "Label", "Value"}); err != nil {
				return err
			}
			for _, s := range node.Series {
				for _, pt := range s.Points {
					if err := w.Write([]string{
						NeutralizeCSVCell(s.Name),
						NeutralizeCSVCell(pt.Label),
						strconv.FormatFloat(pt.Value, 'f', -1, 64),
					}); err != nil {
						return err
					}
				}
			}
		case A2UINodeMetricRow:
			wroteTable = true
			if err := w.Write([]string{"Metric", "Value", "Delta"}); err != nil {
				return err
			}
			for _, item := range node.Items {
				if err := w.Write([]string{
					NeutralizeCSVCell(item.Label),
					NeutralizeCSVCell(item.Value),
					NeutralizeCSVCell(item.Delta),
				}); err != nil {
					return err
				}
			}
		case A2UINodeChecklist:
			wroteTable = true
			if err := w.Write([]string{"Item", "Checked", "Status", "Detail"}); err != nil {
				return err
			}
			for _, item := range node.Items {
				if err := w.Write([]string{
					NeutralizeCSVCell(item.Label),
					strconv.FormatBool(item.Checked),
					NeutralizeCSVCell(string(item.Status)),
					NeutralizeCSVCell(item.Detail),
				}); err != nil {
					return err
				}
			}
		case A2UINodeContainer, A2UINodeText, A2UINodeBadge, A2UINodeForm, A2UINodeInput, A2UINodeActionButton, A2UINodeProgress, A2UINodeDivider:
		}
		for i := range node.Children {
			if err := walk(&node.Children[i]); err != nil {
				return err
			}
		}
		return nil
	}

	for _, root := range bp.effectiveRoots() {
		if err := walk(root); err != nil {
			return nil, wrapError(ErrorCodeUnavailable, "write csv export", err)
		}
	}
	if !wroteTable {
		if err := w.Write([]string{"Title", "UpdatedAt"}); err != nil {
			return nil, wrapError(ErrorCodeUnavailable, "write csv header", err)
		}
		if err := w.Write([]string{NeutralizeCSVCell(view.Title), NeutralizeCSVCell(view.LastRefreshedAt)}); err != nil {
			return nil, wrapError(ErrorCodeUnavailable, "write csv row", err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "flush csv export", err)
	}
	return buf.Bytes(), nil
}

var (
	exportFontOnce sync.Once
	exportTTF      *opentype.Font
	exportFontErr  error
)

func loadExportFont() (*opentype.Font, error) {
	exportFontOnce.Do(func() {
		exportTTF, exportFontErr = opentype.Parse(goregular.TTF)
	})
	return exportTTF, exportFontErr
}

func makeFontFace(ttf *opentype.Font, sizePt float64) (font.Face, error) {
	return opentype.NewFace(ttf, &opentype.FaceOptions{
		Size:    sizePt,
		DPI:     144,
		Hinting: font.HintingFull,
	})
}

func exportBlueprintPNG(view *SavedViewSummary, bp *A2UIBlueprint) ([]byte, error) {
	ttf, err := loadExportFont()
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "load export font", err)
	}
	titleFace, err := makeFontFace(ttf, 16)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "build title font face", err)
	}
	defer func() { _ = titleFace.Close() }()
	bodyFace, err := makeFontFace(ttf, 11)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "build body font face", err)
	}
	defer func() { _ = bodyFace.Close() }()
	smallFace, err := makeFontFace(ttf, 9)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "build small font face", err)
	}
	defer func() { _ = smallFace.Close() }()

	blocks := collectRenderBlocks(bp)
	const (
		imgW    = 1440
		marginX = 56
		headerH = 128
		minH    = 420
		maxH    = 8192
	)
	estH := headerH + 64
	for i := range blocks {
		estH += blocks[i].heightEstimate()
	}
	imgH := max(minH, min(maxH, estH))

	canvas := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
	bg := color.RGBA{R: 250, G: 250, B: 249, A: 255}
	fg := color.RGBA{R: 24, G: 24, B: 27, A: 255}
	muted := color.RGBA{R: 113, G: 113, B: 122, A: 255}
	border := color.RGBA{R: 228, G: 228, B: 231, A: 255}
	accent := color.RGBA{R: 37, G: 99, B: 235, A: 255}
	accentAlt := color.RGBA{R: 16, G: 185, B: 129, A: 255}
	headerBg := color.RGBA{R: 244, G: 244, B: 245, A: 255}

	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)
	drawText(canvas, titleFace, marginX, 64, truncateStr(view.Title, 80), fg)
	metaLine := "Updated: " + view.LastRefreshedAt
	if view.SourceLabel != "" {
		metaLine = view.SourceLabel + "  •  " + metaLine
	}
	drawText(canvas, smallFace, marginX, 98, truncateStr(metaLine, 120), muted)
	drawHLine(canvas, imgW-marginX, 114, border)

	y := 148
	for i := range blocks {
		blk := &blocks[i]
		if y >= imgH-60 {
			break
		}
		switch blk.kind {
		case "text":
			for _, line := range wrapLines(blk.text, 92) {
				if y >= imgH-40 {
					break
				}
				drawText(canvas, bodyFace, marginX, y, line, fg)
				y += 30
			}
			y += 12
		case "metric_row":
			n := len(blk.metrics)
			if n > 0 {
				cardW := (imgW - 2*marginX - (n-1)*20) / n
				for i, m := range blk.metrics {
					x0 := marginX + i*(cardW+20)
					fillRect(canvas, image.Rect(x0, y, x0+cardW, y+88), headerBg)
					strokeRect(canvas, image.Rect(x0, y, x0+cardW, y+88), border)
					drawText(canvas, smallFace, x0+16, y+30, truncateStr(m.Label, 24), muted)
					drawText(canvas, titleFace, x0+16, y+68, truncateStr(m.Value, 20), fg)
				}
				y += 110
			}
		case "table":
			cols := len(blk.headers)
			if cols > 0 {
				tableW := imgW - 2*marginX
				colW := tableW / cols
				fillRect(canvas, image.Rect(marginX, y, marginX+tableW, y+42), headerBg)
				for c, h := range blk.headers {
					drawText(canvas, smallFace, marginX+c*colW+12, y+28, truncateStr(h, 20), fg)
				}
				y += 42
				shown := 0
				for r := range min(len(blk.rows), maxPNGTableRows) {
					if y+36 >= imgH-70 {
						break
					}
					shown++
					drawHLine(canvas, marginX+tableW, y, border)
					for c := range cols {
						cell := ""
						if c < len(blk.rows[r]) {
							cell = blk.rows[r][c]
						}
						drawText(canvas, smallFace, marginX+c*colW+12, y+24, truncateStr(cell, 22), fg)
					}
					y += 34
				}
				drawHLine(canvas, marginX+tableW, y, border)
				if rest := len(blk.rows) - shown; rest > 0 {
					y += 26
					drawText(canvas, smallFace, marginX+12, y, fmt.Sprintf("%d more rows are not in this picture. Save as CSV or PDF to get all of them.", rest), muted)
				}
				y += 24
			}
		case "chart":
			chartH := 240
			chartW := imgW - 2*marginX
			fillRect(canvas, image.Rect(marginX, y, marginX+chartW, y+chartH), color.RGBA{R: 255, G: 255, B: 255, A: 255})
			strokeRect(canvas, image.Rect(marginX, y, marginX+chartW, y+chartH), border)
			renderChartPNG(canvas, smallFace, image.Rect(marginX+20, y+20, marginX+chartW-20, y+chartH-36), blk.chartType, blk.series, accent, accentAlt, fg, muted)
			y += chartH + 28
		case "divider":
			drawHLine(canvas, imgW-marginX, y+8, border)
			y += 24
		}
	}

	// Anything that did not fit is said, whatever kind of block it was.
	if estH > maxH {
		fillRect(canvas, image.Rect(0, imgH-44, imgW, imgH), bg)
		drawText(canvas, smallFace, marginX, imgH-18, "The rest does not fit in one picture. Save as PDF to get all of it.", muted)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "encode png export", err)
	}
	return buf.Bytes(), nil
}

const maxPNGTableRows = 200

type renderBlock struct {
	kind      string
	text      string
	metrics   []A2UINodeItem
	headers   []string
	rows      [][]string
	chartType A2UIChartType
	series    []A2UIChartSeries
}

func (b *renderBlock) heightEstimate() int {
	switch b.kind {
	case "text":
		return max(42, len(wrapLines(b.text, 92))*30+16)
	case "metric_row":
		return 116
	case "table":
		return 48 + min(len(b.rows), maxPNGTableRows)*34 + 54
	case "chart":
		return 276
	default:
		return 32
	}
}

func collectRenderBlocks(bp *A2UIBlueprint) []renderBlock {
	var blocks []renderBlock
	var walk func(n *A2UINode)
	walk = func(n *A2UINode) {
		if n == nil {
			return
		}
		switch n.Type {
		case A2UINodeText:
			txt := strings.TrimSpace(cmp.Or(n.Text, n.Markdown))
			if txt != "" {
				blocks = append(blocks, renderBlock{kind: "text", text: txt})
			}
		case A2UINodeBadge:
			blocks = append(blocks, renderBlock{kind: "text", text: "[" + n.Label + "]"})
		case A2UINodeMetricRow:
			blocks = append(blocks, renderBlock{kind: "metric_row", metrics: n.Items})
		case A2UINodeProgress:
			pct := 0
			if n.Percent != nil {
				pct = *n.Percent
			}
			blocks = append(blocks, renderBlock{kind: "text", text: fmt.Sprintf("%s: %d%% %s", n.Label, pct, n.Detail)})
		case A2UINodeChecklist:
			var lines []string
			if n.Title != "" {
				lines = append(lines, n.Title)
			}
			for _, it := range n.Items {
				mark := "[ ]"
				if it.Checked {
					mark = "[x]"
				}
				lines = append(lines, mark+" "+it.Label)
			}
			blocks = append(blocks, renderBlock{kind: "text", text: strings.Join(lines, "\n")})
		case A2UINodeTable:
			blocks = append(blocks, renderBlock{kind: "table", headers: n.Headers, rows: n.Rows})
		case A2UINodeChart:
			blocks = append(blocks, renderBlock{kind: "chart", chartType: n.ChartType, series: n.Series})
		case A2UINodeDivider:
			blocks = append(blocks, renderBlock{kind: "divider"})
		case A2UINodeContainer, A2UINodeForm, A2UINodeInput, A2UINodeActionButton:
		}
		for i := range n.Children {
			walk(&n.Children[i])
		}
	}
	for _, r := range bp.effectiveRoots() {
		walk(r)
	}
	return blocks
}

func renderChartPNG(img *image.RGBA, face font.Face, rect image.Rectangle, chartType A2UIChartType, series []A2UIChartSeries, c1, c2, fg, muted color.RGBA) {
	if len(series) == 0 || len(series[0].Points) == 0 {
		return
	}
	pts := series[0].Points
	maxVal := 0.0
	for _, s := range series {
		for _, pt := range s.Points {
			if math.Abs(pt.Value) > maxVal {
				maxVal = math.Abs(pt.Value)
			}
		}
	}
	if maxVal == 0 {
		maxVal = 1
	}
	w := rect.Dx()
	h := rect.Dy()
	switch chartType {
	case A2UIChartPie:
		total := 0.0
		for _, pt := range pts {
			if pt.Value > 0 {
				total += pt.Value
			}
		}
		if total <= 0 {
			return
		}
		palette := []color.RGBA{c1, c2, {R: 245, G: 158, B: 11, A: 255}, {R: 239, G: 68, B: 68, A: 255}, {R: 139, G: 92, B: 246, A: 255}}
		cx := rect.Min.X + h/2 + 20
		cy := rect.Min.Y + h/2
		radius := float64(h/2 - 12)
		for py := rect.Min.Y; py < rect.Max.Y; py++ {
			for px := rect.Min.X; px < rect.Min.X+h+40; px++ {
				dx := float64(px - cx)
				dy := float64(py - cy)
				if dx*dx+dy*dy > radius*radius {
					continue
				}
				angle := math.Atan2(dy, dx)
				if angle < 0 {
					angle += 2 * math.Pi
				}
				frac := angle / (2 * math.Pi)
				acc := 0.0
				for idx, pt := range pts {
					if pt.Value <= 0 {
						continue
					}
					acc += pt.Value / total
					if frac <= acc {
						img.SetRGBA(px, py, palette[idx%len(palette)])
						break
					}
				}
			}
		}
		legendX := rect.Min.X + h + 80
		for idx, pt := range pts {
			if idx >= 8 {
				break
			}
			ly := rect.Min.Y + 20 + idx*24
			fillRect(img, image.Rect(legendX, ly-12, legendX+14, ly+2), palette[idx%len(palette)])
			drawText(img, face, legendX+22, ly, fmt.Sprintf("%s (%.1f)", truncateStr(pt.Label, 24), pt.Value), fg)
		}
	case A2UIChartLine:
		lo, hi := chartBounds(series)
		n := longestSeries(series)
		stepX := float64(w) / float64(max(1, n-1))
		toY := func(v float64) int { return rect.Max.Y - int((v-lo)/(hi-lo)*float64(h-12)) }
		fillRect(img, image.Rect(rect.Min.X, toY(0), rect.Max.X, toY(0)+1), muted)
		colors := []color.RGBA{c1, c2, {R: 245, G: 158, B: 11, A: 255}, {R: 139, G: 92, B: 246, A: 255}}
		for si, line := range series {
			col := colors[si%len(colors)]
			for i, pt := range line.Points {
				x, y := rect.Min.X+int(float64(i)*stepX), toY(pt.Value)
				fillRect(img, image.Rect(x-4, y-4, x+4, y+4), col)
				if i > 0 {
					drawLine(img, rect.Min.X+int(float64(i-1)*stepX), toY(line.Points[i-1].Value), x, y, col)
				}
			}
			if len(series) > 1 {
				drawText(img, face, rect.Min.X+si*180, rect.Min.Y+4, truncateStr(line.Name, 18), col)
			}
		}
		for i := range pts {
			drawText(img, face, rect.Min.X+int(float64(i)*stepX)-16, rect.Max.Y+22, truncateStr(pts[i].Label, 8), muted)
		}
	default:
		lo, hi := chartBounds(series)
		n := longestSeries(series)
		slotW := max(1, w/max(1, n))
		barW := max(1, (slotW-slotW/5)/len(series))
		toY := func(v float64) int { return rect.Max.Y - int((v-lo)/(hi-lo)*float64(h-12)) }
		zero := toY(0)
		colors := []color.RGBA{c1, c2, {R: 245, G: 158, B: 11, A: 255}, {R: 139, G: 92, B: 246, A: 255}}
		for si, bars := range series {
			col := colors[si%len(colors)]
			for i, pt := range bars.Points {
				x0 := rect.Min.X + i*slotW + slotW/10 + si*barW
				top, bottom := toY(pt.Value), zero
				if top > bottom {
					top, bottom = bottom, top
				}
				fillRect(img, image.Rect(x0, top, x0+barW, max(bottom, top+2)), col)
			}
			if len(series) > 1 {
				drawText(img, face, rect.Min.X+si*180, rect.Min.Y+4, truncateStr(bars.Name, 18), col)
			}
		}
		fillRect(img, image.Rect(rect.Min.X, zero, rect.Max.X, zero+1), muted)
		every := max(1, 110/slotW)
		for i := 0; i < len(pts); i += every {
			drawText(img, face, rect.Min.X+i*slotW+slotW/10, rect.Max.Y+22, truncateStr(pts[i].Label, 10), muted)
		}
	}
}

// chartBounds returns a value range that always includes zero.
func chartBounds(series []A2UIChartSeries) (lo, hi float64) {
	for _, s := range series {
		for _, pt := range s.Points {
			lo, hi = math.Min(lo, pt.Value), math.Max(hi, pt.Value)
		}
	}
	if hi == lo {
		hi = lo + 1
	}
	return lo, hi
}

func longestSeries(series []A2UIChartSeries) int {
	n := 0
	for _, s := range series {
		n = max(n, len(s.Points))
	}
	return n
}

func drawText(img *image.RGBA, face font.Face, x, y int, text string, col color.RGBA) {
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(text)
}

func fillRect(img *image.RGBA, r image.Rectangle, col color.RGBA) {
	draw.Draw(img, r, &image.Uniform{C: col}, image.Point{}, draw.Src)
}

func drawHLine(img *image.RGBA, x1, y int, col color.RGBA) {
	const marginX = 56
	fillRect(img, image.Rect(marginX, y, x1, y+1), col)
}

func strokeRect(img *image.RGBA, r image.Rectangle, col color.RGBA) {
	fillRect(img, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1), col)
	fillRect(img, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), col)
	fillRect(img, image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y), col)
	fillRect(img, image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y), col)
}

func drawLine(img *image.RGBA, x0, y0, x1, y1 int, col color.RGBA) {
	steps := max(absInt(x1-x0), absInt(y1-y0), 1)
	for i := range steps + 1 {
		t := float64(i) / float64(steps)
		x := x0 + int(math.Round(t*float64(x1-x0)))
		y := y0 + int(math.Round(t*float64(y1-y0)))
		fillRect(img, image.Rect(x-1, y-1, x+2, y+2), col)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func truncateStr(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	if maxRunes <= 1 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-1]) + "…"
}

func wrapLines(s string, maxChars int) []string {
	var out []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			continue
		}
		line := words[0]
		for _, w := range words[1:] {
			if len(line)+1+len(w) > maxChars {
				out = append(out, line)
				line = w
			} else {
				line += " " + w
			}
		}
		out = append(out, line)
	}
	return out
}

type pdfPages struct {
	pages []*bytes.Buffer
	y     float64
}

const (
	pdfLeft   = 48.0
	pdfRight  = 564.0
	pdfTop    = 750.0
	pdfBottom = 60.0
)

func (p *pdfPages) page() *bytes.Buffer { return p.pages[len(p.pages)-1] }

func (p *pdfPages) newPage() {
	p.pages = append(p.pages, &bytes.Buffer{})
	p.y = pdfTop
}

// room starts a new page when less than height is left.
func (p *pdfPages) room(height float64) (started bool) {
	if p.y-height >= pdfBottom {
		return false
	}
	p.newPage()
	return true
}

func (p *pdfPages) text(size, x, y float64, text string) {
	fmt.Fprintf(p.page(), "0 0 0 rg BT /F1 %.1f Tf %.1f %.1f Td (%s) Tj ET\n", size, x, y, escapePDFString(text))
}

func (p *pdfPages) rule(y float64) {
	fmt.Fprintf(p.page(), "0.82 0.82 0.84 RG 0.5 w %.1f %.1f m %.1f %.1f l S\n", pdfLeft, y, pdfRight, y)
}

func exportBlueprintPDF(view *SavedViewSummary, bp *A2UIBlueprint) []byte {
	doc := &pdfPages{}
	doc.newPage()
	doc.text(18, pdfLeft, doc.y, truncateStr(view.Title, 80))
	doc.y -= 20
	meta := "Updated: " + view.LastRefreshedAt
	if view.SourceLabel != "" {
		meta = view.SourceLabel + " - " + meta
	}
	doc.text(9, pdfLeft, doc.y, truncateStr(meta, 110))
	doc.y -= 12
	doc.rule(doc.y)
	doc.y -= 20

	blocks := collectRenderBlocks(bp)
	for i := range blocks {
		blk := &blocks[i]
		switch blk.kind {
		case "text":
			for _, line := range wrapLines(blk.text, 85) {
				doc.room(15)
				doc.text(10, pdfLeft, doc.y, line)
				doc.y -= 15
			}
			doc.y -= 6
		case "metric_row":
			for _, m := range blk.metrics {
				doc.room(16)
				doc.text(11, pdfLeft, doc.y, strings.TrimSpace(m.Label+": "+m.Value+" "+m.Delta))
				doc.y -= 16
			}
			doc.y -= 6
		case "table":
			pdfTable(doc, blk)
		case "chart":
			pdfChart(doc, blk)
		case "divider":
			doc.room(14)
			doc.rule(doc.y)
			doc.y -= 14
		}
	}
	return buildPDF(doc.pages)
}

func pdfTable(doc *pdfPages, blk *renderBlock) {
	cols := len(blk.headers)
	if cols == 0 {
		return
	}
	colW := (pdfRight - pdfLeft) / float64(cols)
	chars := max(3, int(colW/5))
	header := func() {
		for c, h := range blk.headers {
			doc.text(9, pdfLeft+float64(c)*colW, doc.y, truncateStr(h, chars))
		}
		doc.y -= 14
		doc.rule(doc.y + 4)
	}
	doc.room(40)
	header()
	for _, row := range blk.rows {
		if doc.room(13) {
			header()
		}
		for c := range min(cols, len(row)) {
			doc.text(9, pdfLeft+float64(c)*colW, doc.y, truncateStr(row[c], chars))
		}
		doc.y -= 13
	}
	doc.y -= 10
}

func pdfChart(doc *pdfPages, blk *renderBlock) {
	n := longestSeries(blk.series)
	if n == 0 {
		return
	}
	const chartH = 90.0
	doc.room(chartH + 40)
	lo, hi := chartBounds(blk.series)
	baseY := doc.y - chartH
	toY := func(v float64) float64 { return baseY + (v-lo)/(hi-lo)*(chartH-12) }
	step := 500.0 / float64(n)
	barW := math.Max(0.5, step*0.8/float64(len(blk.series)))
	shades := []string{"0.15 0.39 0.92", "0.06 0.73 0.51", "0.96 0.62 0.04", "0.55 0.36 0.96"}
	for si, bars := range blk.series {
		for i, pt := range bars.Points {
			y0, y1 := toY(0), toY(pt.Value)
			fmt.Fprintf(doc.page(), "%s rg %.1f %.1f %.1f %.1f re f\n", shades[si%len(shades)], pdfLeft+float64(i)*step+float64(si)*barW, math.Min(y0, y1), barW, math.Abs(y1-y0))
		}
	}
	doc.rule(toY(0))
	every := max(1, int(math.Ceil(50/step)))
	for i := 0; i < len(blk.series[0].Points); i += every {
		doc.text(8, pdfLeft+float64(i)*step, baseY-11, truncateStr(blk.series[0].Points[i].Label, 10))
	}
	doc.y = baseY - 24
	// The values are listed too, so nothing depends on reading bar heights.
	for _, bars := range blk.series {
		for _, pt := range bars.Points {
			doc.room(12)
			doc.text(8, pdfLeft, doc.y, strings.TrimSpace(bars.Name+"  "+pt.Label+": "+strconv.FormatFloat(pt.Value, 'f', -1, 64)))
			doc.y -= 12
		}
	}
	doc.y -= 8
}

// escapePDFString encodes for the built-in font's Windows-1252 set; other characters become "?".
func escapePDFString(s string) string {
	var b strings.Builder
	for _, r := range s {
		c, ok := charmap.Windows1252.EncodeRune(r)
		if !ok || c < 32 || c == 127 {
			b.WriteByte('?')
			continue
		}
		if c == '(' || c == ')' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

func buildPDF(pages []*bytes.Buffer) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	writeObj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	// Objects: 1 catalog, 2 page tree, 3 font, then a page and its content for every page.
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	writeObj("<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	writeObj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	for i, content := range pages {
		writeObj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		writeObj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()))
	}
	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(offsets)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)
	return buf.Bytes()
}
