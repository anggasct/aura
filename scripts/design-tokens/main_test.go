package main

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func repoPath(parts ...string) string {
	all := append([]string{"..", ".."}, parts...)
	return filepath.Join(all...)
}

func TestTokensMatchFrozenWebBaseline(t *testing.T) {
	tokens, err := loadTokens(repoPath("design", "tokens.json"))
	if err != nil {
		t.Fatalf("loadTokens: %v", err)
	}

	frozen := map[string]map[string]map[string]string{
		"graphite": {
			"light": {
				"bg-canvas":      "#ffffff",
				"bg-rail":        "#f7f7f8",
				"bg-surface":     "#ffffff",
				"bg-subtle":      "#f3f3f5",
				"bg-bubble-user": "#f1f1f4",
				"border-subtle":  "#0a0a0c14",
				"border-strong":  "#0a0a0c29",
				"ink-primary":    "#111113",
				"ink-secondary":  "#4d4d55",
				"ink-muted":      "#5d5d67",
				"accent-bg":      "#111113",
				"accent-ink":     "#ffffff",
				"success-ink":    "#17663e",
				"warn-ink":       "#874e05",
				"warn-bg":        "#8f550414",
				"danger-ink":     "#a61b1b",
				"danger-bg":      "#b91c1c12",
			},
			"dark": {
				"bg-canvas":      "#0a0a0b",
				"bg-rail":        "#101012",
				"bg-surface":     "#131316",
				"bg-subtle":      "#19191d",
				"bg-bubble-user": "#1d1d22",
				"border-subtle":  "#ffffff14",
				"border-strong":  "#ffffff29",
				"ink-primary":    "#f5f5f7",
				"ink-secondary":  "#b4b4bd",
				"ink-muted":      "#93939e",
				"accent-bg":      "#f5f5f7",
				"accent-ink":     "#0a0a0b",
				"success-ink":    "#68d391",
				"warn-ink":       "#e8b366",
				"warn-bg":        "#c78d361f",
				"danger-ink":     "#f08a8a",
				"danger-bg":      "#e066661f",
			},
		},
		"stone": {
			"light": {
				"bg-canvas":      "#faf8f4",
				"bg-rail":        "#f2efe9",
				"bg-surface":     "#fdfcf9",
				"bg-subtle":      "#eeeae2",
				"bg-bubble-user": "#ece7de",
				"border-subtle":  "#1c1a1716",
				"border-strong":  "#1c1a1729",
				"ink-primary":    "#1a1815",
				"ink-secondary":  "#504a42",
				"ink-muted":      "#5d564d",
				"accent-bg":      "#1c1a17",
				"accent-ink":     "#faf8f4",
				"success-ink":    "#1e623f",
				"warn-ink":       "#824d0a",
				"warn-bg":        "#8f550414",
				"danger-ink":     "#a42f2a",
				"danger-bg":      "#b91c1c12",
			},
			"dark": {
				"bg-canvas":      "#11100f",
				"bg-rail":        "#161412",
				"bg-surface":     "#191715",
				"bg-subtle":      "#23201d",
				"bg-bubble-user": "#24211e",
				"border-subtle":  "#f0eae016",
				"border-strong":  "#f0eae029",
				"ink-primary":    "#f2eee7",
				"ink-secondary":  "#b5ada2",
				"ink-muted":      "#9c9489",
				"accent-bg":      "#ebe5dc",
				"accent-ink":     "#141210",
				"success-ink":    "#68d391",
				"warn-ink":       "#e8b366",
				"warn-bg":        "#c78d361f",
				"danger-ink":     "#f08a8a",
				"danger-bg":      "#e066661f",
			},
		},
		"pine": {
			"light": {
				"bg-canvas":      "#fbfcfb",
				"bg-rail":        "#f2f5f3",
				"bg-surface":     "#ffffff",
				"bg-subtle":      "#e9efec",
				"bg-bubble-user": "#eaf0ed",
				"border-subtle":  "#0f171316",
				"border-strong":  "#0f171329",
				"ink-primary":    "#111915",
				"ink-secondary":  "#435249",
				"ink-muted":      "#516157",
				"accent-bg":      "#13211a",
				"accent-ink":     "#fbfcfb",
				"success-ink":    "#17663e",
				"warn-ink":       "#874e05",
				"warn-bg":        "#8f550414",
				"danger-ink":     "#a61b1b",
				"danger-bg":      "#b91c1c12",
			},
			"dark": {
				"bg-canvas":      "#0b0d0c",
				"bg-rail":        "#101311",
				"bg-surface":     "#131614",
				"bg-subtle":      "#1b201d",
				"bg-bubble-user": "#1c221f",
				"border-subtle":  "#ebf2ed16",
				"border-strong":  "#ebf2ed29",
				"ink-primary":    "#f1f4f2",
				"ink-secondary":  "#a7b3ac",
				"ink-muted":      "#8f9c94",
				"accent-bg":      "#e7ede9",
				"accent-ink":     "#0b0d0c",
				"success-ink":    "#68d391",
				"warn-ink":       "#e8b366",
				"warn-bg":        "#c78d361f",
				"danger-ink":     "#f08a8a",
				"danger-bg":      "#e066661f",
			},
		},
	}

	attentionExpected := map[string]map[string]string{
		"graphite": {"light": "#fdf6ea", "dark": "#1b1916"},
		"stone":    {"light": "#faf0dc", "dark": "#211c14"},
		"pine":     {"light": "#faf5e6", "dark": "#1a1a13"},
	}

	for _, palette := range paletteOrder {
		for _, mode := range modeOrder {
			actual := tokens.Palettes[palette][mode]
			for key, want := range frozen[palette][mode] {
				if got := actual[key]; got != want {
					t.Errorf("%s/%s %s: got %q, want %q", palette, mode, key, got, want)
				}
			}
			if got, want := actual["bg-attention"], attentionExpected[palette][mode]; got != want {
				t.Errorf("%s/%s bg-attention: got %q, want %q", palette, mode, got, want)
			}
		}
	}
}

func TestCheckExitsZeroOnCleanTreeAndNonZeroOnSingleByteFlip(t *testing.T) {
	tokensFile := repoPath("design", "tokens.json")
	cssFile := repoPath("web", "workspace", "src", "styles", "tokens.generated.css")
	kotlinFile := repoPath("clients", "mobile", "composeApp", "src", "commonMain", "kotlin", "dev", "aura", "mobile", "ui", "theme", "AuraTokens.generated.kt")

	var stdout, stderr bytes.Buffer
	if code := run([]string{"-check", "-tokens", tokensFile, "-css", cssFile, "-kotlin", kotlinFile}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected -check on repository files to exit 0, got %d (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}

	dir := t.TempDir()
	tmpCSS := filepath.Join(dir, "tokens.generated.css")
	tmpKotlin := filepath.Join(dir, "AuraTokens.generated.kt")

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-write", "-tokens", tokensFile, "-css", tmpCSS, "-kotlin", tmpKotlin}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected -write to exit 0, got %d (stderr=%q)", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-check", "-tokens", tokensFile, "-css", tmpCSS, "-kotlin", tmpKotlin}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected -check after -write to exit 0, got %d (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}

	cssOrig, err := os.ReadFile(tmpCSS)
	if err != nil {
		t.Fatalf("read tmpCSS: %v", err)
	}
	cssMutated := append([]byte(nil), cssOrig...)
	cssMutated[len(cssMutated)-2] ^= 0x01
	if err := os.WriteFile(tmpCSS, cssMutated, 0o600); err != nil {
		t.Fatalf("write mutated css: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-check", "-tokens", tokensFile, "-css", tmpCSS, "-kotlin", tmpKotlin}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected -check to fail after flipping one CSS byte")
	}

	if err := os.WriteFile(tmpCSS, cssOrig, 0o600); err != nil {
		t.Fatalf("restore css: %v", err)
	}
	ktOrig, err := os.ReadFile(tmpKotlin)
	if err != nil {
		t.Fatalf("read tmpKotlin: %v", err)
	}
	ktMutated := append([]byte(nil), ktOrig...)
	ktMutated[len(ktMutated)-2] ^= 0x01
	if err := os.WriteFile(tmpKotlin, ktMutated, 0o600); err != nil {
		t.Fatalf("write mutated kotlin: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-check", "-tokens", tokensFile, "-css", tmpCSS, "-kotlin", tmpKotlin}, &stdout, &stderr); code == 0 {
		t.Fatalf("expected -check to fail after flipping one Kotlin byte")
	}
}

func TestWCAGContrastAcrossAllPalettesAndSurfaces(t *testing.T) {
	tokens, err := loadTokens(repoPath("design", "tokens.json"))
	if err != nil {
		t.Fatalf("loadTokens: %v", err)
	}

	inks := []string{"ink-primary", "ink-secondary", "ink-muted", "success-ink", "warn-ink", "danger-ink"}
	surfaces := []string{"bg-canvas", "bg-rail", "bg-surface", "bg-subtle", "bg-attention"}

	for _, palette := range paletteOrder {
		for _, mode := range modeOrder {
			colors := tokens.Palettes[palette][mode]
			for _, ink := range inks {
				for _, bg := range surfaces {
					ratio := contrastRatio(t, colors[ink], false, colors[bg], false, "")
					if ratio < 4.5 {
						t.Errorf("%s/%s %s on %s: contrast %.2f < 4.50", palette, mode, ink, bg, ratio)
					}
					if ratio < 5.4 {
						t.Errorf("%s/%s %s on %s: contrast %.2f < 5.40", palette, mode, ink, bg, ratio)
					}
				}
			}

			if ratio := contrastRatio(t, colors["accent-ink"], false, colors["accent-bg"], false, ""); ratio < 4.5 {
				t.Errorf("%s/%s accent-ink on accent-bg: contrast %.2f < 4.50", palette, mode, ratio)
			}
			if ratio := contrastRatio(t, colors["warn-ink"], false, colors["warn-bg"], true, colors["bg-surface"]); ratio < 4.5 {
				t.Errorf("%s/%s warn-ink on warn-bg/bg-surface: contrast %.2f < 4.50", palette, mode, ratio)
			}
			if ratio := contrastRatio(t, colors["danger-ink"], false, colors["danger-bg"], true, colors["bg-surface"]); ratio < 4.5 {
				t.Errorf("%s/%s danger-ink on danger-bg/bg-surface: contrast %.2f < 4.50", palette, mode, ratio)
			}
		}
	}
}

type rgbaColor struct {
	r, g, b, a float64
}

func mustRGBA(t *testing.T, raw string, alpha bool) rgbaColor {
	t.Helper()
	r, g, b, a, err := parseHexColor(raw, alpha)
	if err != nil {
		t.Fatalf("parseHexColor(%q): %v", raw, err)
	}
	return rgbaColor{r: float64(r), g: float64(g), b: float64(b), a: float64(a) / 255.0}
}

func compositeOver(fg, bg rgbaColor) rgbaColor {
	return rgbaColor{
		r: fg.r*fg.a + bg.r*(1-fg.a),
		g: fg.g*fg.a + bg.g*(1-fg.a),
		b: fg.b*fg.a + bg.b*(1-fg.a),
		a: 1,
	}
}

func relativeLuminance(c rgbaColor) float64 {
	linear := func(v float64) float64 {
		s := v / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.r) + 0.7152*linear(c.g) + 0.0722*linear(c.b)
}

func contrastRatio(t *testing.T, fgRaw string, fgAlpha bool, bgRaw string, bgAlpha bool, baseRaw string) float64 {
	t.Helper()
	bg := mustRGBA(t, bgRaw, bgAlpha)
	if baseRaw != "" {
		bg = compositeOver(bg, mustRGBA(t, baseRaw, false))
	}
	fg := compositeOver(mustRGBA(t, fgRaw, fgAlpha), bg)
	l1 := relativeLuminance(fg)
	l2 := relativeLuminance(bg)
	return (math.Max(l1, l2) + 0.05) / (math.Min(l1, l2) + 0.05)
}
