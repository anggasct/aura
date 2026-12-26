package inbox

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"strings"
)

type openCursorPayload struct {
	G int    `json:"g"`
	H int    `json:"h"`
	E int64  `json:"e"`
	C int64  `json:"c"`
	K string `json:"k"`
	I string `json:"i"`
}

type doneCursorPayload struct {
	D int64  `json:"d"`
	K string `json:"k"`
	I string `json:"i"`
}

type updateCursorPayload struct {
	C int64  `json:"c"`
	I string `json:"i"`
}

func groupRank(group string) int {
	switch group {
	case GroupWaits:
		return 0
	case GroupDecide:
		return 1
	case GroupProblem:
		return 2
	default:
		return 3
	}
}

func openKeyFor(item *Item) openCursorPayload {
	h := 1
	var e int64
	if item.ExpiresAt != nil && !item.ExpiresAt.IsZero() {
		h = 0
		e = item.ExpiresAt.UTC().UnixNano()
	}
	return openCursorPayload{
		G: groupRank(item.Group),
		H: h,
		E: e,
		C: item.CreatedAt.UTC().UnixNano(),
		K: item.Kind,
		I: item.ID,
	}
}

func compareOpenKey(a, b openCursorPayload) int {
	if c := cmp.Compare(a.G, b.G); c != 0 {
		return c
	}
	if c := cmp.Compare(a.H, b.H); c != 0 {
		return c
	}
	if c := cmp.Compare(a.E, b.E); c != 0 {
		return c
	}
	if c := cmp.Compare(a.C, b.C); c != 0 {
		return c
	}
	if c := cmp.Compare(a.K, b.K); c != 0 {
		return c
	}
	return cmp.Compare(a.I, b.I)
}

func compareOpenItems(a, b *Item) int {
	return compareOpenKey(openKeyFor(a), openKeyFor(b))
}

func encodeOpenCursor(item *Item) string {
	raw, err := json.Marshal(openKeyFor(item))
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeOpenCursor(cursor string) (openCursorPayload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return openCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	var key openCursorPayload
	if err := json.Unmarshal(raw, &key); err != nil {
		return openCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	if key.K == "" || key.I == "" || (key.H != 0 && key.H != 1) || key.G < 0 || key.G > 3 {
		return openCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	return key, nil
}

func doneKeyFor(item *Item) doneCursorPayload {
	var d int64
	if item.DecidedAt != nil && !item.DecidedAt.IsZero() {
		d = item.DecidedAt.UTC().UnixNano()
	} else {
		d = item.CreatedAt.UTC().UnixNano()
	}
	return doneCursorPayload{
		D: d,
		K: item.Kind,
		I: item.ID,
	}
}

func compareDoneKey(a, b doneCursorPayload) int {
	if c := cmp.Compare(b.D, a.D); c != 0 {
		return c
	}
	if c := cmp.Compare(a.K, b.K); c != 0 {
		return c
	}
	return cmp.Compare(a.I, b.I)
}

func compareDoneItems(a, b *Item) int {
	return compareDoneKey(doneKeyFor(a), doneKeyFor(b))
}

func encodeDoneCursor(item *Item) string {
	raw, err := json.Marshal(doneKeyFor(item))
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeDoneCursor(cursor string) (doneCursorPayload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return doneCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	var key doneCursorPayload
	if err := json.Unmarshal(raw, &key); err != nil {
		return doneCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	if key.K == "" || key.I == "" {
		return doneCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	return key, nil
}

func updateKeyFor(item *Item) updateCursorPayload {
	return updateCursorPayload{
		C: item.CreatedAt.UTC().UnixNano(),
		I: item.ID,
	}
}

func compareUpdateKey(a, b updateCursorPayload) int {
	if c := cmp.Compare(b.C, a.C); c != 0 {
		return c
	}
	return cmp.Compare(b.I, a.I)
}

func compareUpdateItems(a, b *Item) int {
	return compareUpdateKey(updateKeyFor(a), updateKeyFor(b))
}

func encodeUpdateCursor(item *Item) string {
	raw, err := json.Marshal(updateKeyFor(item))
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeUpdateCursor(cursor string) (updateCursorPayload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return updateCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	var key updateCursorPayload
	if err := json.Unmarshal(raw, &key); err != nil {
		return updateCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	if key.I == "" || key.C <= 0 {
		return updateCursorPayload{}, errorf(ErrorCodeInvalidCursor, "invalid cursor")
	}
	return key, nil
}
