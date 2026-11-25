package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
)

func TestAgyQuotaProbeUsesConfiguredCommandWithoutAPIKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake-agy")
	script := `#!/bin/sh
if [ "$1" != "-p" ] || [ "$2" != "/usage" ] || [ "$3" != "--output-format" ] || [ "$4" != "json" ]; then exit 3; fi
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
	probe := startAgyQuotaProbe(context.Background(), cfg, "claude-sonnet-4-6")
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
	result := <-startAgyQuotaProbe(ctx, cfg, "gemini-2.5-flash")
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
