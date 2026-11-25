package executor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type stubExecutor struct {
	Executor
	id string
}

func (s stubExecutor) ID() string { return s.id }

func TestRegistryRegisterGetAndSortedIDs(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(nil); err == nil {
		t.Fatal("nil executor accepted")
	}
	if err := r.Register(stubExecutor{id: ""}); err == nil {
		t.Fatal("empty executor ID accepted")
	}
	for _, id := range []string{"pi", "codex", "grok"} {
		if err := r.Register(stubExecutor{id: id}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}
	if err := r.Register(stubExecutor{id: "codex"}); err == nil {
		t.Fatal("duplicate executor accepted")
	}
	if got, ok := r.Get("grok"); !ok || got.ID() != "grok" {
		t.Fatalf("Get(grok) = %v, %v", got, ok)
	}
	if _, ok := r.Get("missing"); ok {
		t.Fatal("missing executor reported present")
	}
	want := []string{"codex", "grok", "pi"}
	if got := r.IDs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
}

func TestLocalAuthChecksEnvAndAuthFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TEST_EXEC_KEY", "")
	t.Setenv("TEST_EXEC_HOME", "")

	if LocalAuth("TEST_EXEC_KEY", "TEST_EXEC_HOME", ".testexec") {
		t.Fatal("reported ready without key or auth.json")
	}

	t.Setenv("TEST_EXEC_KEY", "secret")
	if !LocalAuth("TEST_EXEC_KEY", "TEST_EXEC_HOME", ".testexec") {
		t.Fatal("env key not detected")
	}

	t.Setenv("TEST_EXEC_KEY", "")
	customHome := t.TempDir()
	t.Setenv("TEST_EXEC_HOME", customHome)
	if LocalAuth("TEST_EXEC_KEY", "TEST_EXEC_HOME", ".testexec") {
		t.Fatal("empty custom home reported ready")
	}
	if err := os.WriteFile(filepath.Join(customHome, "auth.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !LocalAuth("TEST_EXEC_KEY", "TEST_EXEC_HOME", ".testexec") {
		t.Fatal("custom home auth.json not detected")
	}

	t.Setenv("TEST_EXEC_HOME", "")
	defaultDir := filepath.Join(home, ".testexec")
	if err := os.MkdirAll(defaultDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultDir, "auth.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !LocalAuth("TEST_EXEC_KEY", "TEST_EXEC_HOME", ".testexec") {
		t.Fatal("default home auth.json not detected")
	}
}

func TestEventErrorAndQuoteShell(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"error":{"message":"nested boom"}}`, "nested boom"},
		{`{"message":"top boom"}`, "top boom"},
		{`{"error":"string boom"}`, "string boom"},
		{`{}`, "agent returned an error"},
	}
	for _, tc := range cases {
		var event map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.raw), &event); err != nil {
			t.Fatal(err)
		}
		if got := EventError(event); got != tc.want {
			t.Errorf("EventError(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	if got := QuoteShell("a 'b' c"); got != `'a '\''b'\'' c'` {
		t.Fatalf("QuoteShell = %q", got)
	}
}
