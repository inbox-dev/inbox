package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestAgyQuotaProbeUsesConfiguredCommandWithoutAPIKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake-agy")
	script := `#!/bin/sh
if [ "$1" != "usage" ] || [ "$2" != "--json" ]; then exit 3; fi
if [ -n "$GOOGLE_API_KEY" ] || [ -n "$GEMINI_API_KEY" ]; then exit 4; fi
sleep 0.2
printf '%s' '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.48}]},{"name":"Claude third party","buckets":[{"window":"weekly","remaining_fraction":0.29}]}]}}}'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_API_KEY", "fake-secret")
	t.Setenv("GEMINI_API_KEY", "fake-secret")
	cfg := settings.Defaults()
	agy := cfg.Engines["agy"]
	agy.Command = path
	cfg.Engines["agy"] = agy
	started := time.Now()
	probe := startAgyQuotaProbe(context.Background(), cfg, "agy", "claude-sonnet-4-6")
	if time.Since(started) > 100*time.Millisecond {
		t.Fatal("quota command blocked its caller")
	}
	result := <-probe
	if result.Err != nil || result.At == "" || result.Left["7d"] != 29 || result.Left["5h"] != 0 || !json.Valid(result.Quota) {
		t.Fatalf("unexpected quota result: %+v", result)
	}
}

func TestAgyQuotaProbeRespectsRoundCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slow-agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	agy := cfg.Engines["agy"]
	agy.Command = path
	cfg.Engines["agy"] = agy
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := <-startAgyQuotaProbe(ctx, cfg, "agy", "gemini-2.5-flash")
	if result.Err == nil || len(result.Quota) != 0 {
		t.Fatalf("canceled quota probe returned data: %+v", result)
	}
}

func TestAgyQuotaLeftDoesNotBorrowAnotherModelGroup(t *testing.T) {
	quota := json.RawMessage(`{"groups":[{"name":"Claude third party","buckets":[{"window":"5h","remaining_fraction":0.9}]}]}`)
	if left := agyQuotaLeft(quota, "gemini-2.5-flash"); left != nil {
		t.Fatalf("Gemini borrowed Claude quota: %+v", left)
	}
	if left := agyQuotaLeft(quota, "unsupported-model"); left != nil {
		t.Fatalf("unsupported model borrowed quota: %+v", left)
	}
}

func TestFormatQuotaTextSupportsAgyGroups(t *testing.T) {
	quota := json.RawMessage(`{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.82},{"window":"weekly","remaining_fraction":0.95}]},{"name":"Claude and GPT models","buckets":[{"window":"5h","remaining_fraction":1.0},{"window":"weekly","remaining_fraction":0.75}]}]}`)
	got := formatQuotaText("agy", quota, "gemini-2.5-pro", "zh")
	if !strings.Contains(got, "5h 剩 82%") || !strings.Contains(got, "7d 剩 95%") || strings.Contains(got, "Claude") {
		t.Fatalf("unexpected formatted agy quota: %q", got)
	}
	// Blank model (fresh inbox init default) renders all available agy groups.
	gotDefault := formatQuotaText("agy", quota, "", "zh")
	if !strings.Contains(gotDefault, "Gemini: 5h 剩 82%") || !strings.Contains(gotDefault, "Claude/GPT: 5h 剩 100%") {
		t.Fatalf("expected all agy groups when model is blank, got: %q", gotDefault)
	}
	gotDefaultEN := formatQuotaText("agy", quota, "", "en")
	if !strings.Contains(gotDefaultEN, "Gemini: 5h: 82% left") || !strings.Contains(gotDefaultEN, "Claude/GPT: 5h: 100% left") {
		t.Fatalf("expected English agy groups when model is blank, got: %q", gotDefaultEN)
	}
}

func TestFinishAgyRecoversStaleErrorAndSchedulesTransientRetry(t *testing.T) {
	root := workspace.New(t.TempDir())
	if err := root.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := root.Task("agy-resilience")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: root, active: map[string]*process{}}
	cfg := settings.Defaults()
	cfg.Language = "en"
	draft := filepath.Join(taskDir, ".run", "next-receipt.md")

	// 1. Stale conversation-level ERROR on an otherwise clean completed turn recovers.
	state := &eventState{
		agyRawStatus:    "ERROR",
		agyTurnComplete: true,
		final:           "Done.",
		failed:          "conversation error",
	}
	if handled := svc.finishAgy(cfg, taskDir, "agy", draft, workspace.Meta{Engine: "agy"}, state, nil); handled {
		t.Fatal("stale error recovery should fall through to normal completion, not short-circuit")
	}
	if state.failed != "" || !state.completed {
		t.Fatalf("expected stale error to recover, got failed=%q completed=%v", state.failed, state.completed)
	}

	// 2. Zero-step transient network startup error schedules bounded retry.
	retryState := &eventState{answer: "continue", resume: true}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Engine: "agy"}); err != nil {
		t.Fatal(err)
	}
	if handled := svc.finishAgy(cfg, taskDir, "agy", draft, workspace.Meta{Engine: "agy"}, retryState, errors.New("Post https://example.invalid: EOF")); !handled {
		t.Fatal("expected transient zero-step startup error to schedule retry")
	}
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.AgyStartRetry == nil || meta.AgyStartRetry.Attempt != 1 || meta.AgyStartRetry.Answer != "continue" || !meta.AgyStartRetry.Resume {
		t.Fatalf("unexpected retry metadata: %+v", meta.AgyStartRetry)
	}
}
