package agy

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
)

var (
	authErrRE         = regexp.MustCompile(`(?i)\b(?:401|403|UNAUTHENTICATED|PERMISSION_DENIED|FAILED_PRECONDITION)\b|sign in`)
	transientNetErrRE = regexp.MustCompile(`(?i)\b(?:EOF|TLS handshake timeout|context deadline exceeded)\b|connection refused|reset by peer|i/o timeout|service unavailable|authentication failed or timed out|no such host|network is unreachable|invalid model selection[^\n]*--effort is not supported`)
	serviceUnavailRE  = regexp.MustCompile(`(?i)service unavailab|\b503\b`)
	eofErrRE          = regexp.MustCompile(`(?i)\bEOF\b`)
	timeoutErrRE      = regexp.MustCompile(`(?i)timeout|timed out|context deadline exceeded`)
	modelCatalogErrRE = regexp.MustCompile(`(?i)invalid model selection[^\n]*--effort is not supported`)
	networkConnErrRE  = regexp.MustCompile(`(?i)connection refused|reset by peer|no such host|network is unreachable`)
	startupErrURLRE   = regexp.MustCompile(`https?://\S+`)
)

// IsTransientStartupError classifies zero-step network startup errors that are
// safe to retry with backoff, excluding authentication failures.
func IsTransientStartupError(errText string) bool {
	if strings.TrimSpace(errText) == "" || authErrRE.MatchString(errText) {
		return false
	}
	return transientNetErrRE.MatchString(errText)
}

// ShortenError compacts verbose transport prefixes from agy CLI errors.
func ShortenError(msg string) string {
	msg = strings.ReplaceAll(msg, "request failed: Post ", "")
	msg = strings.ReplaceAll(msg, "Post ", "")
	msg = strings.ReplaceAll(msg, "Get ", "")
	msg = strings.ReplaceAll(msg, `"`, "")
	msg = strings.ReplaceAll(msg, "failed to send message: send failed; already reported to the user: ", "")
	return strings.TrimSpace(strings.Join(strings.Fields(msg), " "))
}

// FormatStartupError translates verbose transient startup errors into a short,
// localized label suitable for receipt status lines (full details stay in progress.log).
func FormatStartupError(msg, lang string) string {
	switch {
	case serviceUnavailRE.MatchString(msg):
		return i18n.T(lang, "runner.startup_err.service_unavailable")
	case eofErrRE.MatchString(msg):
		return i18n.T(lang, "runner.startup_err.eof")
	case timeoutErrRE.MatchString(msg):
		return i18n.T(lang, "runner.startup_err.timeout")
	case modelCatalogErrRE.MatchString(msg):
		return i18n.T(lang, "runner.startup_err.model_catalog")
	case networkConnErrRE.MatchString(msg):
		return i18n.T(lang, "runner.startup_err.network")
	}
	cleaned := ShortenError(startupErrURLRE.ReplaceAllString(msg, ""))
	cleaned = strings.TrimLeft(cleaned, ":; -")
	cleaned = strings.TrimRight(cleaned, ":; -")
	if cleaned == "" {
		return i18n.T(lang, "runner.startup_err.network")
	}
	r := []rune(cleaned)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return cleaned
}

// UsageTotalTokens extracts total token count from an agy usage payload.
func UsageTotalTokens(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	if v, ok := m["total_tokens"].(float64); ok && v > 0 {
		return int(v)
	}
	total := 0
	for _, key := range []string{"input_tokens", "output_tokens", "prompt_tokens", "completion_tokens"} {
		if v, ok := m[key].(float64); ok && v > 0 {
			total += int(v)
		}
	}
	return total
}

// QuotaLeft selects the model's quota group and reports remaining percentage per window.
func QuotaLeft(raw json.RawMessage, model string) map[string]int {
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
	wantGemini := !wantThirdParty && (strings.Contains(model, "gemini") || strings.Contains(model, "orchestrator"))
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

// FormatQuota renders a human-readable localized quota summary line.
// When model is explicitly set, only its matching quota group is shown.
// When model is blank (CLI default), all non-empty quota groups are shown so
// fresh workspaces still display agy quota without pinning a model.
func FormatQuota(raw json.RawMessage, model, lang string) string {
	var data struct {
		Groups []quotaGroup `json:"groups"`
	}
	if json.Unmarshal(raw, &data) != nil || len(data.Groups) == 0 {
		return ""
	}
	if strings.TrimSpace(model) == "" {
		var rendered []string
		for _, g := range data.Groups {
			text := formatQuotaGroup(g, lang)
			if text == "" {
				continue
			}
			if label := shortQuotaGroupName(g.Name); label != "" && len(data.Groups) > 1 {
				rendered = append(rendered, label+": "+text)
			} else {
				rendered = append(rendered, text)
			}
		}
		return strings.Join(rendered, " | ")
	}
	left := QuotaLeft(raw, model)
	if len(left) == 0 {
		return ""
	}
	lowerModel := strings.ToLower(model)
	wantThirdParty := strings.Contains(lowerModel, "claude") || strings.Contains(lowerModel, "sonnet") || strings.Contains(lowerModel, "opus") || strings.Contains(lowerModel, "gpt")
	for _, group := range data.Groups {
		name := strings.ToLower(group.Name)
		if wantThirdParty && !strings.Contains(name, "claude") && !strings.Contains(name, "gpt") || !wantThirdParty && !strings.Contains(name, "gemini") {
			continue
		}
		return formatQuotaGroup(group, lang)
	}
	return ""
}

type quotaGroup struct {
	Name    string `json:"name"`
	Buckets []struct {
		Window            string   `json:"window"`
		RemainingFraction *float64 `json:"remaining_fraction"`
		ResetTime         string   `json:"reset_time"`
	} `json:"buckets"`
}

func shortQuotaGroupName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lower, "gemini"):
		return "Gemini"
	case strings.Contains(lower, "claude") && strings.Contains(lower, "gpt"):
		return "Claude/GPT"
	case strings.Contains(lower, "claude"):
		return "Claude"
	case strings.Contains(lower, "gpt"):
		return "GPT"
	default:
		return strings.TrimSpace(name)
	}
}

func formatQuotaGroup(group quotaGroup, lang string) string {
	left := map[string]int{}
	reset := map[string]string{}
	for _, bucket := range group.Buckets {
		if bucket.Window == "" || bucket.RemainingFraction == nil || math.IsNaN(*bucket.RemainingFraction) || math.IsInf(*bucket.RemainingFraction, 0) {
			continue
		}
		label := bucket.Window
		if label == "weekly" {
			label = "7d"
		}
		left[label] = int(math.Round(math.Max(0, math.Min(100, *bucket.RemainingFraction*100))))
		reset[label] = bucket.ResetTime
	}
	if len(left) == 0 {
		return ""
	}
	order := []string{"5h", "7d"}
	for label := range left {
		if label != "5h" && label != "7d" {
			order = append(order, label)
		}
	}
	if len(order) > 2 {
		sort.Strings(order[2:])
	}
	var parts []string
	for _, label := range order {
		percent, ok := left[label]
		if !ok {
			continue
		}
		part := i18n.Tf(lang, "quota.remaining", label, fmt.Sprintf("%d%%", percent))
		if at, err := time.Parse(time.RFC3339, reset[label]); err == nil && at.Unix() > 0 {
			at = at.Local()
			format := "01-02 15:04"
			if at.Format("2006-01-02") == time.Now().Format("2006-01-02") {
				format = "15:04"
			}
			part += " " + i18n.Tf(lang, "quota.reset", at.Format(format))
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " · ")
}
