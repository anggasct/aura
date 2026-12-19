package benchmark

import (
	"math"
	"testing"
)

func TestPassAtKAndPassPowK(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		n           int
		c           int
		k           int
		wantPassAtK float64
		wantPassPow float64
	}{
		{name: "zero_passing", n: 5, c: 0, k: 1, wantPassAtK: 0.0, wantPassPow: 0.0},
		{name: "all_passing", n: 5, c: 5, k: 3, wantPassAtK: 1.0, wantPassPow: 1.0},
		{name: "n_minus_c_less_than_k", n: 5, c: 3, k: 3, wantPassAtK: 1.0, wantPassPow: 0.6 * 0.6 * 0.6},
		{name: "exact_3_of_5_k2", n: 5, c: 2, k: 2, wantPassAtK: 1.0 - 3.0/10.0, wantPassPow: 0.16},
		{name: "exact_1_of_3_k1", n: 3, c: 1, k: 1, wantPassAtK: 1.0 / 3.0, wantPassPow: 1.0 / 3.0},
		{name: "exact_2_of_3_k2", n: 3, c: 2, k: 2, wantPassAtK: 1.0, wantPassPow: 4.0 / 9.0},
		{name: "exact_1_of_10_k5", n: 10, c: 1, k: 5, wantPassAtK: 0.5, wantPassPow: math.Pow(0.1, 5)},
		{name: "exact_5_of_10_k3", n: 10, c: 5, k: 3, wantPassAtK: 1.0 - 10.0/120.0, wantPassPow: 0.125},
		{name: "invalid_n_zero", n: 0, c: 0, k: 1, wantPassAtK: 0.0, wantPassPow: 0.0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotAt := PassAtK(tc.n, tc.c, tc.k)
			if math.Abs(gotAt-tc.wantPassAtK) > 1e-12 {
				t.Errorf("PassAtK(%d, %d, %d) = %.12f, want %.12f", tc.n, tc.c, tc.k, gotAt, tc.wantPassAtK)
			}
			gotPow := PassPowK(tc.n, tc.c, tc.k)
			if math.Abs(gotPow-tc.wantPassPow) > 1e-12 {
				t.Errorf("PassPowK(%d, %d, %d) = %.12f, want %.12f", tc.n, tc.c, tc.k, gotPow, tc.wantPassPow)
			}
		})
	}
}

func TestCacheHitRatio(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cached int64
		prompt int64
		want   float64
	}{
		{name: "zero_prompt", cached: 0, prompt: 0, want: 0.0},
		{name: "negative_prompt", cached: 10, prompt: -5, want: 0.0},
		{name: "zero_cached", cached: 0, prompt: 1000, want: 0.0},
		{name: "half_cached", cached: 500, prompt: 1000, want: 0.5},
		{name: "clamped_at_one", cached: 1200, prompt: 1000, want: 1.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CacheHitRatio(tc.cached, tc.prompt)
			if math.Abs(got-tc.want) > 1e-12 {
				t.Errorf("CacheHitRatio(%d, %d) = %f, want %f", tc.cached, tc.prompt, got, tc.want)
			}
		})
	}
}

func TestPercentileMS(t *testing.T) {
	t.Parallel()

	if got := PercentileMS(nil, 50); got != 0 {
		t.Fatalf("empty PercentileMS = %d, want 0", got)
	}
	values := []int64{500, 100, 400, 200, 300, 1000, 600, 700, 800, 900}
	if got := PercentileMS(values, 50); got != 500 {
		t.Errorf("p50 = %d, want 500", got)
	}
	if got := PercentileMS(values, 95); got != 1000 {
		t.Errorf("p95 = %d, want 1000", got)
	}
	if got := PercentileMS([]int64{42}, 95); got != 42 {
		t.Errorf("single element p95 = %d, want 42", got)
	}
}
