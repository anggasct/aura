package desktop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
)

var builtinSensitiveAppTokens = []string{
	"1password",
	"com.1password",
	"bitwarden",
	"com.bitwarden",
	"keepassxc",
	"org.keepassxc",
	"keepass",
	"keychainaccess",
	"keychain access",
	"com.apple.keychainaccess",
	"com.apple.passwords",
	"apple passwords",
	"credentialmanager",
	"credential manager",
	"gnome-keyring",
	"seahorse",
	"kwallet",
	"lastpass",
	"dashlane",
	"enpass",
	"nordpass",
	"protonpass",
}

var builtinSensitiveTitleTokens = []string{
	"incognito",
	"inprivate",
	"private browsing",
	"private window",
	"credential manager",
	"keychain access",
	"1password",
	"bitwarden",
	"keepassxc",
}

func IsBuiltinSensitiveApp(appID, windowTitle string) bool {
	appLower := strings.ToLower(strings.TrimSpace(appID))
	if appLower != "" {
		if appLower == "passwords" {
			return true
		}
		for _, tok := range builtinSensitiveAppTokens {
			if strings.Contains(appLower, tok) {
				return true
			}
		}
	}
	titleLower := strings.ToLower(strings.TrimSpace(windowTitle))
	if titleLower != "" {
		for _, tok := range builtinSensitiveTitleTokens {
			if strings.Contains(titleLower, tok) {
				return true
			}
		}
	}
	return false
}

func MatchesAppList(appID string, list []string) bool {
	candidate := strings.TrimSpace(appID)
	if candidate == "" {
		return false
	}
	for _, entry := range list {
		if strings.EqualFold(strings.TrimSpace(entry), candidate) {
			return true
		}
	}
	return false
}

func NormalizeSensitiveApps(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || strings.Contains(trimmed, "*") {
			return nil, Errorf(ErrorCodeInvalidArgument, "sensitive_apps entries must be non-empty and must not contain wildcards")
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out, nil
}

func CollectMaskRects(snap *AccessibilitySnapshot, allowedApps []string, paddingPx int) []image.Rectangle {
	return CollectMaskRectsWithPolicy(snap, allowedApps, nil, true, paddingPx)
}

func CollectMaskRectsWithPolicy(snap *AccessibilitySnapshot, allowedApps, sensitiveApps []string, builtinDenylistEnabled bool, paddingPx int) []image.Rectangle {
	if snap == nil {
		return nil
	}
	if paddingPx < 0 {
		paddingPx = 0
	}
	rects := slices.Clone(snap.MaskedRects)
	var walk func(nodes []A11yNode)
	walk = func(nodes []A11yNode) {
		for i := range nodes {
			n := &nodes[i]
			shouldMask := n.PasswordField
			if !shouldMask && len(allowedApps) > 0 && !MatchesAppList(n.AppID, allowedApps) {
				shouldMask = true
			}
			if !shouldMask && MatchesAppList(n.AppID, sensitiveApps) {
				shouldMask = true
			}
			if !shouldMask && builtinDenylistEnabled && IsBuiltinSensitiveApp(n.AppID, n.WindowTitle) {
				shouldMask = true
			}
			if shouldMask && !n.Bounds.Empty() {
				rects = append(rects, expandRect(n.Bounds, paddingPx))
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(snap.Nodes)

	focusedBlocked := false
	if snap.FocusedAppID != "" {
		if len(allowedApps) > 0 && !MatchesAppList(snap.FocusedAppID, allowedApps) {
			focusedBlocked = true
		}
		if MatchesAppList(snap.FocusedAppID, sensitiveApps) {
			focusedBlocked = true
		}
	}
	if !focusedBlocked && builtinDenylistEnabled && IsBuiltinSensitiveApp(snap.FocusedAppID, snap.FocusedWindow) {
		focusedBlocked = true
	}
	if focusedBlocked && snap.DisplayWidth > 0 && snap.DisplayHeight > 0 {
		full := image.Rect(0, 0, snap.DisplayWidth, snap.DisplayHeight)
		covers := false
		for _, r := range rects {
			if full.In(r) {
				covers = true
				break
			}
		}
		if !covers {
			rects = append(rects, full)
		}
	}
	return rects
}

func expandRect(r image.Rectangle, pad int) image.Rectangle {
	return image.Rect(r.Min.X-pad, r.Min.Y-pad, r.Max.X+pad, r.Max.Y+pad)
}

func ApplyRedactionMask(src image.Image, rects []image.Rectangle) (maskedImg *image.NRGBA, maskedCount int) {
	bounds := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Src)

	black := image.NewUniform(color.NRGBA{R: 0, G: 0, B: 0, A: 255})
	masked := 0
	for _, r := range rects {
		clipped := r.Sub(bounds.Min).Intersect(dst.Bounds())
		if clipped.Empty() {
			continue
		}
		draw.Draw(dst, clipped, black, image.Point{}, draw.Src)
		masked++
	}
	return dst, masked
}

func EncodeMaskedPNG(src image.Image, rects []image.Rectangle, maxBytes int) (*MaskedCapture, error) {
	if src == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "source image must not be nil")
	}
	masked, count := ApplyRedactionMask(src, rects)
	var buf bytes.Buffer
	if err := png.Encode(&buf, masked); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "encode masked png")
	}
	if maxBytes > 0 && buf.Len() > maxBytes {
		return nil, Errorf(ErrorCodeResourceExhausted, "masked screenshot exceeds %d bytes", maxBytes)
	}
	return &MaskedCapture{
		PNGBytes:    buf.Bytes(),
		Width:       masked.Bounds().Dx(),
		Height:      masked.Bounds().Dy(),
		Perceptual:  ComputeDHash(masked),
		MaskedCount: count,
	}, nil
}

func EncodeMaskedPreviewJPEG(src image.Image, rects []image.Rectangle, maxWidth, maxHeight, maxBytes int) (jpegBytes []byte, width, height int, err error) {
	if src == nil {
		return nil, 0, 0, Errorf(ErrorCodeInvalidArgument, "source image must not be nil")
	}
	masked, _ := ApplyRedactionMask(src, rects)
	resized := downscaleNearest(masked, maxWidth, maxHeight)

	for _, quality := range []int{75, 55, 40, 25} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: quality}); err != nil {
			return nil, 0, 0, Wrapf(ErrorCodeBackendFailed, err, "encode preview jpeg")
		}
		if maxBytes <= 0 || buf.Len() <= maxBytes {
			return buf.Bytes(), resized.Bounds().Dx(), resized.Bounds().Dy(), nil
		}
	}
	return nil, 0, 0, Errorf(ErrorCodeResourceExhausted, "preview frame exceeds max_frame_bytes")
}

func RenderCrosshairPNG(pngBytes []byte, target image.Rectangle) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "decode png for crosshair")
	}
	bounds := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Src)

	clipped := target.Intersect(dst.Bounds())
	if !clipped.Empty() {
		red := color.NRGBA{R: 239, G: 68, B: 68, A: 255}
		for x := clipped.Min.X; x < clipped.Max.X; x++ {
			for t := range 2 {
				if y := clipped.Min.Y + t; y < clipped.Max.Y {
					dst.SetNRGBA(x, y, red)
				}
				if y := clipped.Max.Y - 1 - t; y >= clipped.Min.Y {
					dst.SetNRGBA(x, y, red)
				}
			}
		}
		for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
			for t := range 2 {
				if x := clipped.Min.X + t; x < clipped.Max.X {
					dst.SetNRGBA(x, y, red)
				}
				if x := clipped.Max.X - 1 - t; x >= clipped.Min.X {
					dst.SetNRGBA(x, y, red)
				}
			}
		}
		cx := clipped.Min.X + clipped.Dx()/2
		cy := clipped.Min.Y + clipped.Dy()/2
		for d := -12; d <= 12; d++ {
			if cx+d >= 0 && cx+d < dst.Bounds().Dx() {
				dst.SetNRGBA(cx+d, cy, red)
			}
			if cy+d >= 0 && cy+d < dst.Bounds().Dy() {
				dst.SetNRGBA(cx, cy+d, red)
			}
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "encode crosshair png")
	}
	return out.Bytes(), nil
}

func ComputeDHash(img image.Image) string {
	if img == nil {
		return ""
	}
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		return ""
	}
	var gray [8][9]uint32
	for y := range 8 {
		sy := b.Min.Y + (y*b.Dy())/8
		for x := range 9 {
			sx := b.Min.X + (x*b.Dx())/9
			r, g, bl, _ := img.At(sx, sy).RGBA()
			gray[y][x] = (299*r + 587*g + 114*bl) / 1000
		}
	}
	var hash uint64
	var bit uint
	for y := range 8 {
		for x := range 8 {
			if gray[y][x] > gray[y][x+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return fmt.Sprintf("%016x", hash)
}

func downscaleNearest(src *image.NRGBA, maxW, maxH int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if (maxW <= 0 || w <= maxW) && (maxH <= 0 || h <= maxH) {
		return src
	}
	tw, th := w, h
	if maxW > 0 && tw > maxW {
		th = max(1, (th*maxW)/tw)
		tw = maxW
	}
	if maxH > 0 && th > maxH {
		tw = max(1, (tw*maxH)/th)
		th = maxH
	}
	dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
	for y := range th {
		sy := b.Min.Y + (y*h)/th
		for x := range tw {
			sx := b.Min.X + (x*w)/tw
			dst.SetNRGBA(x, y, src.NRGBAAt(sx, sy))
		}
	}
	return dst
}

func SanitizeAndBoundSnapshot(snap *AccessibilitySnapshot, maxNodes, maxDepth, maxBytes int) *AccessibilitySnapshot {
	if snap == nil {
		return nil
	}
	if maxNodes <= 0 {
		maxNodes = 250
	}
	if maxDepth <= 0 {
		maxDepth = 12
	}
	out := *snap
	out.MaskedRects = slices.Clone(snap.MaskedRects)
	count := 0
	truncated := snap.Truncated

	var cloneNodes func(in []A11yNode, depth int) []A11yNode
	cloneNodes = func(in []A11yNode, depth int) []A11yNode {
		if depth > maxDepth {
			if len(in) > 0 {
				truncated = true
			}
			return nil
		}
		var res []A11yNode
		for i := range in {
			if count >= maxNodes {
				truncated = true
				break
			}
			count++
			n := in[i]
			n.States = slices.Clone(n.States)
			if n.PasswordField {
				n.Name = "[redacted]"
			}
			if len(n.Children) > 0 {
				n.Children = cloneNodes(n.Children, depth+1)
			}
			res = append(res, n)
		}
		return res
	}
	out.Nodes = cloneNodes(snap.Nodes, 1)
	out.Truncated = truncated

	if maxBytes > 0 {
		for len(out.Nodes) > 0 {
			raw, err := json.Marshal(&out)
			if err != nil || len(raw) <= maxBytes {
				break
			}
			out.Nodes = out.Nodes[:len(out.Nodes)/2]
			out.Truncated = true
		}
	}
	return &out
}
