package turn

import "testing"

func TestTaintSourceLiveVision(t *testing.T) {
	if !IsValidTaintSource(TaintSourceLiveVision) {
		t.Fatal("TaintSourceLiveVision must be valid")
	}
	if !IsRequestTaintSource(TaintSourceLiveVision) {
		t.Fatal("TaintSourceLiveVision must be a request taint source")
	}
	mark := TaintMark{Source: TaintSourceLiveVision}
	if got := mark.Label(); got != "live vision input" {
		t.Fatalf("Label() = %q, want %q", got, "live vision input")
	}
	raw, err := EncodeTaintMark(mark)
	if err != nil {
		t.Fatalf("EncodeTaintMark: %v", err)
	}
	decoded, ok := DecodeTaintMark(raw)
	if !ok || decoded.Source != TaintSourceLiveVision {
		t.Fatalf("DecodeTaintMark() = (%+v, %v), want (%s, true)", decoded, ok, TaintSourceLiveVision)
	}
}
