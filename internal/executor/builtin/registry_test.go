package builtin

import (
	"reflect"
	"testing"
)

func TestNewRegistryContainsAllFourBuiltins(t *testing.T) {
	r := NewRegistry()
	want := []string{"agy", "codex", "grok", "pi"}
	if got := r.IDs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
	for _, id := range want {
		e, ok := r.Get(id)
		if !ok || e.ID() != id || e.DisplayName() == "" {
			t.Fatalf("invalid builtin %q: %v %v", id, e, ok)
		}
	}
}
