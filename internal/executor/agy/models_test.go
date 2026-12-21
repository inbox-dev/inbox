package agy

import (
	"reflect"
	"testing"
)

func TestParseModelListNormalizesAndDeduplicates(t *testing.T) {
	raw := []byte(`
model-alpha-high        Alpha (High)
model-alpha-xhigh       Alpha (XHigh)
model-alpha-medium      Alpha (Medium)
model-alpha-low         Alpha (Low)
model-beta-medium       Beta (Medium)
model-orchestrator      Orchestrator
`)
	got := ParseModelList(raw)
	want := []string{"model-alpha", "model-beta", "model-orchestrator"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseModelList() = %v, want %v", got, want)
	}
}
