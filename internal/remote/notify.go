package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
)

var pushHTTPClient = &http.Client{Timeout: 4 * time.Second}

// PushPayload describes one mobile push notification triggered by remote sync.
type PushPayload struct {
	Event    string `json:"event"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Task     string `json:"task,omitempty"`
	Status   string `json:"status,omitempty"`
	DeepLink string `json:"url,omitempty"`
}

// BuildObsidianDeepLink returns an obsidian://open URI targeting a synced file
// inside the user's remote vault directory.
func BuildObsidianDeepLink(remoteDir, relPath string) string {
	vault := filepath.Base(filepath.Clean(remoteDir))
	if vault == "" || vault == "." || vault == string(filepath.Separator) {
		return ""
	}
	file := strings.TrimSuffix(filepath.ToSlash(strings.TrimPrefix(relPath, "/")), ".md")
	if file == "" {
		return "obsidian://open?vault=" + url.QueryEscape(vault)
	}
	return "obsidian://open?vault=" + url.QueryEscape(vault) + "&file=" + url.QueryEscape(file)
}

// SendPush delivers a mobile notification synchronously to a Bark, ntfy, or
// generic webhook endpoint configured in remote.notify_url.
func SendPush(ctx context.Context, rawURL string, payload PushPayload) error {
	target := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if target == "" {
		return nil
	}
	req, err := buildPushRequest(ctx, target, payload)
	if err != nil {
		return err
	}
	resp, err := pushHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("push endpoint returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func notifyPushAsync(cfg settings.Config, payload PushPayload) {
	target := strings.TrimSpace(cfg.Remote.NotifyURL)
	if target == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := SendPush(ctx, target, payload); err != nil {
			slog.Warn("remote push failed", "event", payload.Event, "error", err)
		}
	}()
}

func buildPushRequest(ctx context.Context, target string, payload PushPayload) (*http.Request, error) {
	parsed, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	host := strings.ToLower(parsed.Hostname())
	switch {
	case strings.Contains(host, "ntfy"):
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(payload.Body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Title", payload.Title)
		req.Header.Set("Tags", "inbox_tray")
		if payload.DeepLink != "" {
			req.Header.Set("Click", payload.DeepLink)
		}
		return req, nil
	case strings.Contains(host, "day.app") || strings.Contains(host, "bark"):
		body, err := marshalNoEscape(map[string]string{
			"title": payload.Title,
			"body":  payload.Body,
			"group": "inbox",
			"url":   payload.DeepLink,
		})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		return req, nil
	default:
		body, err := marshalNoEscape(payload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		return req, nil
	}
}

func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func pushAckPayload(lang, remoteDir, relPath, taskName, action, snippet string) PushPayload {
	short := compactSnippet(snippet, 60)
	isZH := strings.HasPrefix(strings.ToLower(lang), "zh")
	title := "Inbox · Received"
	if isZH {
		title = "Inbox · 已收到"
	}
	body := formatPushAckBody(isZH, taskName, action, short)
	return PushPayload{
		Event:    "ack",
		Title:    title,
		Body:     body,
		Task:     taskName,
		DeepLink: BuildObsidianDeepLink(remoteDir, relPath),
	}
}

func formatPushAckBody(isZH bool, taskName, action, short string) string {
	if taskName == "" {
		if isZH {
			return "新任务已入队：" + short
		}
		return "New task queued: " + short
	}
	if isZH {
		switch action {
		case "close":
			return taskName + " · 已收到关单"
		case "later":
			return taskName + " · 已移入暂缓"
		default:
			if short != "" {
				return taskName + " · 已收到回复：" + short
			}
			return taskName + " · 已收到回复"
		}
	}
	return taskName + " · " + action + " queued"
}

func pushTaskReadyPayload(lang, remoteDir, relPath, taskName, status, fault, receipt string) (PushPayload, bool) {
	isZH := strings.HasPrefix(strings.ToLower(lang), "zh")
	title := readyPushTitle(isZH, status, fault != "")
	if title == "" {
		return PushPayload{}, false
	}
	body := taskName
	if summary := extractSummarySnippet(receipt, 80); summary != "" {
		body = taskName + "\n" + summary
	}
	return PushPayload{
		Event:    "task_ready",
		Title:    title,
		Body:     body,
		Task:     taskName,
		Status:   status,
		DeepLink: BuildObsidianDeepLink(remoteDir, relPath),
	}, true
}

func readyPushTitle(isZH bool, status string, isFault bool) string {
	if isFault {
		if isZH {
			return "Inbox · 执行异常"
		}
		return "Inbox · Needs attention (error)"
	}
	switch status {
	case "needs-you":
		if isZH {
			return "Inbox · 待你确认"
		}
		return "Inbox · Needs your input"
	case "your-todo":
		if isZH {
			return "Inbox · 待你处理"
		}
		return "Inbox · Action needed"
	case "review":
		if isZH {
			return "Inbox · 已完成"
		}
		return "Inbox · Ready for review"
	default:
		return ""
	}
}

func extractSummarySnippet(receipt string, maxRunes int) string {
	_, body := splitFrontmatterQuick(normalizeNewlines(receipt))
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "<!--") {
			continue
		}
		clean := strings.ReplaceAll(trimmed, "**", "")
		runes := []rune(clean)
		if len(runes) > maxRunes {
			return string(runes[:maxRunes]) + "…"
		}
		return clean
	}
	return ""
}

func splitFrontmatterQuick(text string) (string, string) {
	if !strings.HasPrefix(text, "---\n") {
		return "", text
	}
	if end := strings.Index(text[4:], "\n---\n"); end >= 0 {
		return text[4 : 4+end], text[4+end+5:]
	}
	return "", text
}
