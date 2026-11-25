package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
)

var agyStartRetryDelays = []time.Duration{2 * time.Second, 4 * time.Second, 6 * time.Second}

const (
	agyQuotaMaxAttempts = 3
	agyQuotaRetryDelay  = time.Second
)

var (
	agyAuthErrRE         = regexp.MustCompile(`(?i)\b(?:401|403|UNAUTHENTICATED|PERMISSION_DENIED|FAILED_PRECONDITION)\b|sign in`)
	agyTransientNetErrRE = regexp.MustCompile(`(?i)\b(?:EOF|TLS handshake timeout|context deadline exceeded)\b|connection refused|reset by peer|i/o timeout`)
)

func isAgyTransientStartupError(errText string) bool {
	if strings.TrimSpace(errText) == "" || agyAuthErrRE.MatchString(errText) {
		return false
	}
	return agyTransientNetErrRE.MatchString(errText)
}

type agyQuotaResult struct {
	Quota json.RawMessage
	At    string
	Left  map[string]int
	Err   error
}

// startAgyQuotaProbe never waits for /usage on the receipt handoff path. The
// caller owns the returned channel and ties parent to the current round.
func startAgyQuotaProbe(parent context.Context, cfg settings.Config, model string) <-chan agyQuotaResult {
	result := make(chan agyQuotaResult, 1)
	go func() {
		defer close(result)
		command := cfg.Engines["agy"].Command
		if command == "" {
			result <- agyQuotaResult{Err: errors.New("agy command is not configured")}
			return
		}
		env := make([]string, 0, len(os.Environ()))
		for _, item := range os.Environ() {
			key, _, _ := strings.Cut(item, "=")
			if key != "GOOGLE_API_KEY" && key != "GEMINI_API_KEY" {
				env = append(env, item)
			}
		}
		var lastErr error
		for attempt := 1; attempt <= agyQuotaMaxAttempts; attempt++ {
			ctx, cancel := context.WithTimeout(parent, 15*time.Second)
			cmd := exec.CommandContext(ctx, command, "-p", "/usage", "--output-format", "json")
			configureCommand(cmd)
			cmd.Cancel = func() error { stopCommand(cmd); return nil }
			cmd.Env = env
			cmd.WaitDelay = 2 * time.Second
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			output, err := cmd.Output()
			ctxErr := ctx.Err()
			cancel()
			if err != nil {
				if ctxErr != nil {
					err = ctxErr
				}
				errText := strings.TrimSpace(stderr.String())
				lastErr = fmt.Errorf("agy usage probe: %w", err)
				if attempt < agyQuotaMaxAttempts && parent.Err() == nil && isAgyTransientStartupError(errText+" "+err.Error()) {
					select {
					case <-parent.Done():
						result <- agyQuotaResult{Err: parent.Err()}
						return
					case <-time.After(agyQuotaRetryDelay):
						continue
					}
				}
				result <- agyQuotaResult{Err: lastErr}
				return
			}
			var envelope struct {
				Status  string `json:"status"`
				Error   string `json:"error"`
				Command struct {
					Name string          `json:"name"`
					Data json.RawMessage `json:"data"`
				} `json:"command"`
			}
			if err := json.Unmarshal(output, &envelope); err != nil {
				result <- agyQuotaResult{Err: fmt.Errorf("agy usage response: %w", err)}
				return
			}
			var data map[string]json.RawMessage
			if envelope.Status != "SUCCESS" || envelope.Command.Name != "usage" || json.Unmarshal(envelope.Command.Data, &data) != nil || data == nil {
				detail := strings.TrimSpace(stderr.String() + " " + envelope.Error)
				lastErr = errors.New("agy usage response did not contain a successful usage object")
				if attempt < agyQuotaMaxAttempts && parent.Err() == nil && isAgyTransientStartupError(detail) {
					select {
					case <-parent.Done():
						result <- agyQuotaResult{Err: parent.Err()}
						return
					case <-time.After(agyQuotaRetryDelay):
						continue
					}
				}
				result <- agyQuotaResult{Err: lastErr}
				return
			}
			result <- agyQuotaResult{Quota: envelope.Command.Data, At: time.Now().Format(time.RFC3339), Left: agyQuotaLeft(envelope.Command.Data, model)}
			return
		}
		result <- agyQuotaResult{Err: lastErr}
	}()
	return result
}

// agyQuotaLeft selects the model's quota group and reports remaining percent.
func agyQuotaLeft(raw json.RawMessage, model string) map[string]int {
	var data struct {
		Groups []struct {
			Name    string `json:"name"`
			Buckets []struct {
				Window            string   `json:"window"`
				RemainingFraction *float64 `json:"remaining_fraction"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if json.Unmarshal(raw, &data) != nil || len(data.Groups) == 0 {
		return nil
	}
	model = strings.ToLower(model)
	wantThirdParty := strings.Contains(model, "claude") || strings.Contains(model, "sonnet") || strings.Contains(model, "opus") || strings.Contains(model, "gpt")
	wantGemini := !wantThirdParty && strings.Contains(model, "gemini")
	if !wantThirdParty && !wantGemini {
		return nil
	}
	selected := -1
	for i := range data.Groups {
		name := strings.ToLower(data.Groups[i].Name)
		if wantThirdParty && (strings.Contains(name, "claude") || strings.Contains(name, "gpt")) || wantGemini && strings.Contains(name, "gemini") {
			selected = i
			break
		}
	}
	if selected < 0 {
		return nil
	}
	left := map[string]int{}
	for _, bucket := range data.Groups[selected].Buckets {
		if bucket.Window == "" || bucket.RemainingFraction == nil || math.IsNaN(*bucket.RemainingFraction) || math.IsInf(*bucket.RemainingFraction, 0) {
			continue
		}
		label := bucket.Window
		if label == "weekly" {
			label = "7d"
		}
		left[label] = int(math.Round(math.Max(0, math.Min(100, *bucket.RemainingFraction*100))))
	}
	if len(left) == 0 {
		return nil
	}
	return left
}
