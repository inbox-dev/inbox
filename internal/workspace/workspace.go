// Package workspace owns the portable on-disk format. Receipts are the state source.
package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
)

type Paths struct{ Root string }

const DefaultProjectDir = "_general"

func New(root string) Paths           { return Paths{Root: filepath.Clean(root)} }
func (p Paths) Internal() string      { return filepath.Join(p.Root, ".inbox") }
func (p Paths) State() string         { return filepath.Join(p.Root, ".inbox", "state") }
func (p Paths) Queue() string         { return filepath.Join(p.Root, ".inbox", "queue") }
func (p Paths) TasksDir() string      { return filepath.Join(p.Root, ".inbox", "tasks") }
func (p Paths) Task(id string) string { return filepath.Join(p.Root, ".inbox", "tasks", id) }
func (p Paths) ProjectsDir() string   { return filepath.Join(p.Root, "projects") }
func (p Paths) Project(name string) string {
	return filepath.Join(p.Root, "projects", NormalizeProject(name))
}
func (p Paths) ProjectArchive(name string) string { return filepath.Join(p.Project(name), "archive") }
func (p Paths) ProjectArtifacts(name string) string {
	return filepath.Join(p.Project(name), "artifacts")
}
func (p Paths) ProjectKnowledge(name string) string {
	return filepath.Join(p.Project(name), "knowledge")
}
func (p Paths) Settings() string { return filepath.Join(p.Root, "settings") }
func (p Paths) Config() string   { return filepath.Join(p.Root, "settings", "config.json") }

// SafeProjectName reports whether name is a safe single-segment project folder name.
func SafeProjectName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 80 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// NormalizeProject maps empty or unsafe project names to DefaultProjectDir ("_general").
func NormalizeProject(name string) string {
	name = strings.TrimSpace(name)
	if SafeProjectName(name) {
		return name
	}
	return DefaultProjectDir
}

func (p Paths) Ensure() error {
	for _, dir := range []string{
		".inbox/state",
		".inbox/queue",
		".inbox/tasks",
		"projects",
		"settings/skills",
		"settings/schedules",
	} {
		if err := os.MkdirAll(filepath.Join(p.Root, filepath.FromSlash(dir)), 0700); err != nil {
			return err
		}
	}
	return nil
}

// AtomicWrite replaces a complete file. It never deletes the previous version first.
func AtomicWrite(path string, data []byte, mode os.FileMode) (err error) {
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return atomicRename(f.Name(), path)
}

// ReadDocument accepts the flat scalar frontmatter used in task templates.
// Malformed/unclosed frontmatter stays in the body so user text is never discarded.
func ReadDocument(text string) (map[string]string, string) {
	fields := map[string]string{}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return fields, text
	}
	end := strings.Index(text[4:], "\n---\n")
	if end < 0 {
		return fields, text
	}
	head := text[4 : 4+end]
	for _, line := range strings.Split(head, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.ContainsAny(key, " \t{}[]") {
			return map[string]string{}, text
		}
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, `"`) {
			var decoded string
			if json.Unmarshal([]byte(value), &decoded) == nil {
				value = decoded
			}
		} else if strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") {
			value = strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		}
		fields[strings.TrimSpace(key)] = value
	}
	return fields, text[4+end+5:]
}

func Document(fields map[string]string, body string) string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out strings.Builder
	out.WriteString("---\n")
	for _, key := range keys {
		value, _ := json.Marshal(fields[key])
		fmt.Fprintf(&out, "%s: %s\n", key, value)
	}
	out.WriteString("---\n")
	out.WriteString(body)
	return out.String()
}

var idPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func SafeID(id string) bool { return len(id) <= 120 && idPattern.MatchString(id) && !windowsDevice(id) }
func windowsDevice(id string) bool {
	for _, name := range []string{"con", "prn", "aux", "nul", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9", "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9"} {
		if id == name {
			return true
		}
	}
	return false
}
func NewID(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
		if b.Len() >= 55 {
			break
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" || windowsDevice(id) {
		id = "task"
	}
	return id
}

var (
	comments      = regexp.MustCompile(`(?s)<!--.*?-->`)
	replyHeadings = buildReplyHeadings()
)

func buildReplyHeadings() map[string]bool {
	m := map[string]bool{"## Your Reply": true}
	for _, heading := range i18n.AllValues("receipt.heading.reply") {
		m["## "+heading] = true
	}
	return m
}

func SplitAnswer(text string) (head, answer string) {
	offset := 0
	fenced := false
	for offset < len(text) {
		rel := strings.IndexByte(text[offset:], '\n')
		var rawLine string
		var nextOffset int
		if rel < 0 {
			rawLine = text[offset:]
			nextOffset = len(text)
		} else {
			rawLine = text[offset : offset+rel]
			nextOffset = offset + rel + 1
		}
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
		}
		if !fenced && replyHeadings[trimmed] {
			answer = strings.TrimSpace(comments.ReplaceAllString(text[nextOffset:], ""))
			answer = strings.TrimSpace(strings.ReplaceAll(answer, "&nbsp;", ""))
			return text[:offset], answer
		}
		offset = nextOffset
	}
	return text, ""
}

// TimestampLayout is the human-readable local datetime layout used in receipt
// frontmatter (no RFC3339 "T" separator or timezone offset).
const TimestampLayout = time.DateTime

// FormatTimestamp formats t in local time using TimestampLayout ("2006-01-02 15:04:05").
func FormatTimestamp(t time.Time) string {
	return t.Local().Format(TimestampLayout)
}

// ParseTimestamp parses local receipt timestamps ("2006-01-02 15:04:05",
// "2006-01-02 15:04") as well as RFC3339 and RFC3339Nano values.
func ParseTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{TimestampLayout, "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// CompareTimestamps orders two timestamp strings chronologically when both
// parse, falling back cleanly when one or both are empty/unparseable.
func CompareTimestamps(a, b string) int {
	ta, oka := ParseTimestamp(a)
	tb, okb := ParseTimestamp(b)
	if oka && okb {
		switch {
		case ta.Before(tb):
			return -1
		case ta.After(tb):
			return 1
		default:
			return 0
		}
	}
	if oka != okb {
		if oka {
			return 1
		}
		return -1
	}
	return strings.Compare(a, b)
}

// IsValidStatus reports whether s is a supported canonical task status.
func IsValidStatus(s string) bool {
	switch s {
	case "running", "needs-you", "your-todo", "review", "later", "closed":
		return true
	default:
		return false
	}
}

// IsHandoffStatus reports whether s can trigger automatic early receipt handoff.
func IsHandoffStatus(s string) bool {
	switch s {
	case "needs-you", "your-todo", "review":
		return true
	default:
		return false
	}
}

// IsStopHookStatus reports whether s is accepted by the agent stop hook.
func IsStopHookStatus(s string) bool {
	switch s {
	case "needs-you", "your-todo", "review", "closed":
		return true
	default:
		return false
	}
}

// IsAcceptedReceiptStatus reports whether s is accepted when publishing a round receipt.
func IsAcceptedReceiptStatus(s string) bool {
	switch s {
	case "needs-you", "your-todo", "review", "closed", "later":
		return true
	default:
		return false
	}
}

func Status(text string) string { f, _ := ReadDocument(text); return f["status"] }
func Receipt(status, language, conclusion string) string {
	first := i18n.T(language, "receipt.heading.conclusion")
	last := i18n.T(language, "receipt.heading.reply")
	body := fmt.Sprintf("## %s\n\n%s\n\n## %s\n", first, conclusion, last)
	return Document(map[string]string{"status": status, "updated": FormatTimestamp(time.Now())}, body)
}

// FileLink formats a local Markdown link. A base directory produces a relative
// link for files inside that directory; other files use a file URI.
func FileLink(path string, baseDir ...string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	target := ""
	if len(baseDir) > 0 {
		if rel, err := filepath.Rel(baseDir[0], path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			target = filepath.ToSlash(rel)
		}
	}
	if target == "" {
		uriPath := filepath.ToSlash(path)
		if !strings.HasPrefix(uriPath, "/") {
			uriPath = "/" + uriPath
		}
		target = (&url.URL{Scheme: "file", Path: uriPath}).String()
	} else {
		target = (&url.URL{Path: target}).String()
	}
	target = strings.ReplaceAll(strings.ReplaceAll(target, "(", "%28"), ")", "%29")
	label := strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ").Replace(filepath.Base(abs))
	return "[" + label + "](" + target + ")"
}

// ReceiptFileLink formats a Markdown link for a task-internal file shown in a
// receipt. When receiptDir lives under <workspace>/.inbox/tasks/<id>, it emits a
// workspace-root-relative path (/.inbox/tasks/<id>/...) so links resolve
// identically in VS Code's visual Markdown editor, plain-text Markdown, and
// Obsidian whether opened via work views (action/, doing/, done/, later/),
// project archives, or canonical .inbox/tasks/<id>/receipt.md.
func ReceiptFileLink(path, receiptDir string) string {
	absPath, err := filepath.Abs(path)
	if err == nil {
		path = absPath
	}
	absDir, err := filepath.Abs(receiptDir)
	if err == nil {
		receiptDir = absDir
	}
	if filepath.Base(filepath.Dir(receiptDir)) == "tasks" && filepath.Base(filepath.Dir(filepath.Dir(receiptDir))) == ".inbox" {
		root := filepath.Dir(filepath.Dir(filepath.Dir(receiptDir)))
		if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			target := "/" + (&url.URL{Path: filepath.ToSlash(rel)}).String()
			target = strings.ReplaceAll(strings.ReplaceAll(target, "(", "%28"), ")", "%29")
			label := strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ").Replace(filepath.Base(path))
			return "[" + label + "](" + target + ")"
		}
	}
	return FileLink(path, receiptDir)
}

type Meta struct {
	Title               string          `json:"title,omitempty"`
	Naming              *PendingNaming  `json:"naming,omitempty"`
	HandedBack          bool            `json:"handed_back,omitempty"`
	HandoffStatus       string          `json:"handoff_status,omitempty"`
	RoundID             string          `json:"round_id,omitempty"`
	RoundStarted        string          `json:"round_started,omitempty"`
	Runs                []ExecutionRun  `json:"runs,omitempty"`
	ExecutionSessionID  string          `json:"execution_session_id,omitempty"`
	ExecutionStartedAt  string          `json:"execution_started_at,omitempty"`
	ExecutionStartEvent string          `json:"execution_start_event,omitempty"`
	ProcessIdentity     string          `json:"process_identity,omitempty"`
	ReceiptEngine       string          `json:"receipt_engine,omitempty"`
	ReceiptModel        string          `json:"receipt_model,omitempty"`
	ReceiptEffort       string          `json:"receipt_effort,omitempty"`
	Quota               json.RawMessage `json:"quota,omitempty"`
	QuotaAt             string          `json:"quota_at,omitempty"`
	Engine              string          `json:"engine,omitempty"`
	Model               string          `json:"model,omitempty"`
	ActiveModel         string          `json:"active_model,omitempty"`
	ActiveEffort        string          `json:"active_effort,omitempty"`
	ServiceTier         string          `json:"service_tier,omitempty"`
	Effort              string          `json:"reasoning_effort,omitempty"`
	SessionID           string          `json:"session_id,omitempty"`
	Project             string          `json:"project,omitempty"`
	Goal                string          `json:"goal,omitempty"`
	Round               int             `json:"round"`
	Queued              bool            `json:"queued,omitempty"`
	PID                 int             `json:"pid,omitempty"`
	Started             string          `json:"started,omitempty"`
	Updated             string          `json:"updated,omitempty"`
	Pending             string          `json:"pending,omitempty"`
	LastAnswer          string          `json:"last_answer,omitempty"`
	Schedule            string          `json:"schedule,omitempty"`
	PreviousStatus      string          `json:"previous_status,omitempty"`
	Fault               string          `json:"fault,omitempty"`
	Usage               json.RawMessage `json:"usage,omitempty"`
	AgyStartRetry       *AgyStartRetry  `json:"agy_start_retry,omitempty"`
	Parent              string          `json:"parent,omitempty"`
	ContextTokens       int64           `json:"context_tokens,omitempty"`
	ContextWindow       int64           `json:"context_window,omitempty"`
	Steps               int             `json:"steps,omitempty"`
}

// IsSubtask reports whether this task was spawned under a parent Inbox task.
func (m Meta) IsSubtask() bool {
	return strings.TrimSpace(m.Parent) != ""
}

// ResetSession clears session-bound identity and telemetry when starting a
// fresh underlying conversation (for example after switching engine or model).
func (m *Meta) ResetSession() {
	m.SessionID = ""
	m.ExecutionSessionID = ""
	m.ExecutionStartedAt = ""
	m.ExecutionStartEvent = ""
	m.ContextTokens = 0
	m.ContextWindow = 0
	m.Steps = 0
	m.Quota = nil
	m.QuotaAt = ""
	m.Usage = nil
}

// SubtaskRef records a child task spawned under a parent task without racing on session.json.
type SubtaskRef struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at,omitempty"`
}

func subtasksIndexPath(parentTaskDir string) string {
	return filepath.Join(parentTaskDir, ".run", "subtasks.jsonl")
}

// RecordSubtask appends childID to parentTaskDir/.run/subtasks.jsonl using an
// atomic O_APPEND write so concurrent subtask spawns and daemon intake never
// overwrite each other's entries. ReadSubtasks deduplicates on read.
func RecordSubtask(parentTaskDir, childID string) error {
	if !SafeID(childID) {
		return fmt.Errorf("invalid subtask id %q", childID)
	}
	if filepath.Base(filepath.Clean(parentTaskDir)) == childID {
		return fmt.Errorf("subtask %q cannot be its own parent", childID)
	}
	if _, err := os.Stat(parentTaskDir); err != nil {
		return err
	}
	existing, err := ReadSubtasks(parentTaskDir)
	if err != nil {
		return err
	}
	for _, ref := range existing {
		if ref.ID == childID {
			return nil
		}
	}
	line, err := json.Marshal(SubtaskRef{ID: childID, CreatedAt: time.Now().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Join(parentTaskDir, ".run"), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(subtasksIndexPath(parentTaskDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		return err
	}
	return f.Sync()
}

// ReadSubtasks returns the recorded child tasks of parentTaskDir in creation order.
func ReadSubtasks(parentTaskDir string) ([]SubtaskRef, error) {
	data, err := os.ReadFile(subtasksIndexPath(parentTaskDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []SubtaskRef
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ref SubtaskRef
		if json.Unmarshal([]byte(line), &ref) != nil || !SafeID(ref.ID) || seen[ref.ID] {
			continue
		}
		seen[ref.ID] = true
		out = append(out, ref)
	}
	return out, nil
}

// AgyStartRetry schedules automatic re-dispatch after a zero-step transient startup failure.
type AgyStartRetry struct {
	Attempt int       `json:"attempt"`
	RetryAt time.Time `json:"retry_at"`
	Reason  string    `json:"reason,omitempty"`
	Answer  string    `json:"answer,omitempty"`
	Resume  bool      `json:"resume,omitempty"`
}

type ExecutionRun struct {
	RoundID             string          `json:"round_id"`
	Engine              string          `json:"engine,omitempty"`
	Started             string          `json:"started,omitempty"`
	SessionID           string          `json:"session_id,omitempty"`
	SessionConfirmed    bool            `json:"session_confirmed,omitempty"`
	ExecutionStartedAt  string          `json:"execution_started_at,omitempty"`
	ExecutionStartEvent string          `json:"execution_start_event,omitempty"`
	AgyQuota            json.RawMessage `json:"agy_quota,omitempty"`
	QuotaAt             string          `json:"quota_at,omitempty"`
}

// PendingNaming survives restarts without delaying the task's first round.
type PendingNaming struct {
	Slug    bool `json:"slug"`
	Project bool `json:"project"`
}

func ReadMeta(task string) (Meta, error) {
	var m Meta
	data, err := os.ReadFile(filepath.Join(task, ".run", "session.json"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(data, &m)
	return m, err
}
func WriteMeta(task string, m Meta) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWrite(filepath.Join(task, ".run", "session.json"), append(data, '\n'), 0600)
}

type Task struct {
	ID, Path, Status string
	Meta             Meta
}

func List(p Paths) ([]Task, error) {
	entries, err := os.ReadDir(p.TasksDir())
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if !SafeID(entry.Name()) {
			slog.Warn("skipping invalid task directory", "task", entry.Name())
			continue
		}
		task := p.Task(entry.Name())
		data, err := os.ReadFile(filepath.Join(task, "receipt.md"))
		if err != nil {
			out = append(out, Task{ID: entry.Name(), Path: task, Status: "needs-you", Meta: Meta{Fault: fmt.Sprintf("receipt unreadable: %v", err)}})
			continue
		}
		meta, err := ReadMeta(task)
		if err != nil {
			out = append(out, Task{ID: entry.Name(), Path: task, Status: "needs-you", Meta: Meta{Fault: fmt.Sprintf("metadata unreadable: %v", err)}})
			continue
		}
		fields, _ := ReadDocument(string(data))
		if proj := strings.TrimSpace(fields["project"]); SafeProjectName(proj) {
			meta.Project = proj
		}
		out = append(out, Task{ID: entry.Name(), Path: task, Status: fields["status"], Meta: meta})
	}
	return out, nil
}

// QueueReply persists user intent independently of a receipt being replaced.
// The content key deduplicates the same draft while it is still pending.
func QueueReply(task, text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("reply is empty")
	}
	if len(text) > 8<<20 {
		return fmt.Errorf("reply exceeds 8 MiB")
	}
	if _, err := os.Stat(filepath.Join(task, "receipt.md")); err != nil {
		return err
	}
	dir := filepath.Join(task, ".run", "reply-inbox")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(text))
	name := hex.EncodeToString(sum[:]) + ".md"
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return AtomicWrite(path, []byte(text), 0600)
}
