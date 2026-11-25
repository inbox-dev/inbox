package phone

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const quietSeconds = 10
const sendWord = "发出"
const sendHintZH = "写完后在最后一行写「发出」。"
const sendHintEN = "Write send as the last line to submit."
const boxSendHint = "写完在最后一行写「发出」。"
const newKey = "new"

var imageRE = regexp.MustCompile(`src="data:image/(png|jpe?g|gif|webp|heic|heif);base64,([A-Za-z0-9+/=\s]+)"`)
var commentRE = regexp.MustCompile(`(?s)<!--.*?-->`)
var markdownLinkRE = regexp.MustCompile(`\[([^\]]*)\]\((?:vscode://[^)]+|file://[^)]+)\)`)

func alreadyTaken(r record, plain string) bool { return r.Taken == hashPlain(plain) }

type record struct {
	Note          string `json:"note,omitempty"`
	Baseline      string `json:"baseline,omitempty"`
	AwaitBaseline bool   `json:"await_baseline,omitempty"`
	Taken         string `json:"taken,omitempty"`
	SentReceipt   string `json:"sent_receipt,omitempty"`
	LegacyTaken   string `json:"legacy_taken,omitempty"`
}
type phoneState struct {
	New    record            `json:"new"`
	Items  map[string]record `json:"items"`
	NextAt int64             `json:"next_at,omitempty"`
}

func Sync(ctx context.Context, p workspace.Paths, cfg settings.Config) error {
	if !cfg.Phone.Enabled {
		return nil
	}
	if runtime.GOOS != "darwin" {
		return errors.New("Apple Notes sync is available only on macOS")
	}
	return SyncWithClient(ctx, p, cfg, appleClient{account: cfg.Phone.Account, folder: cfg.Phone.Folder})
}

// SyncWithClient is also used by isolated tests; callers opt in through phone.enabled.
func SyncWithClient(ctx context.Context, p workspace.Paths, cfg settings.Config, client Client) error {
	if !cfg.Phone.Enabled {
		return nil
	}
	statePath := filepath.Join(p.Root, ".state", "phone.json")
	state := phoneState{Items: map[string]record{}}
	if data, err := os.ReadFile(statePath); err == nil {
		if err = json.Unmarshal(data, &state); err != nil {
			return fmt.Errorf("phone state: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if state.Items == nil {
		state.Items = map[string]record{}
	}
	now := time.Now()
	if now.Unix() < state.NextAt {
		return nil
	}
	state.NextAt = now.Add(5 * time.Minute).Unix() // failure backoff; changed to ten seconds after a complete pass
	if err := saveState(statePath, state); err != nil {
		return err
	}
	if err := syncPass(ctx, p, cfg, client, &state); err != nil {
		return err
	}
	state.NextAt = now.Add(10 * time.Second).Unix()
	return saveState(statePath, state)
}

func saveState(path string, state phoneState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return workspace.AtomicWrite(path, append(data, '\n'), 0600)
}
func digest(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:12]) }
func title(id string) string { return id }
func heading(lang string) string {
	if lang == "en" {
		return "Your reply"
	}
	return "你的答复"
}
func newTitle(lang string) string {
	if lang == "en" {
		return "New request"
	}
	return "新委托"
}
func sentTitle(lang string) string {
	if lang == "en" {
		return "Received"
	}
	return "已收到"
}
func hint(lang string, compatible ...bool) string {
	if lang == "en" {
		return sendHintEN
	}
	if len(compatible) > 0 && compatible[0] {
		return boxSendHint
	}
	return sendHintZH
}
func stripLinks(text string) string {
	return markdownLinkRE.ReplaceAllString(commentRE.ReplaceAllString(strings.ReplaceAll(text, "&nbsp;", " "), ""), "$1")
}
func noteHTML(title, body string) string {
	out := []string{"<h1>" + html.EscapeString(title) + "</h1>"}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "## ") {
			out = append(out, "<h2>"+html.EscapeString(strings.TrimPrefix(line, "## "))+"</h2>")
		} else if strings.TrimSpace(line) == "" {
			out = append(out, "<div><br></div>")
		} else {
			text := html.EscapeString(strings.TrimLeft(line, " "))
			text = regexp.MustCompile(`\*\*(.+?)\*\*`).ReplaceAllString(text, "<b>$1</b>")
			out = append(out, "<div>"+strings.Repeat("&nbsp;", len(line)-len(strings.TrimLeft(line, " ")))+text+"</div>")
		}
	}
	return strings.Join(out, "\n")
}
func noteForTask(id, receipt, lang string, compatible ...bool) string {
	head, _ := workspace.SplitAnswer(receipt)
	lines := strings.Split(head, "\n")
	var selected []string
	keep := false
	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			name := strings.TrimPrefix(line, "## ")
			keep = name == "结论" || name == "要你定的" || name == "异常" || name == "Conclusion" || name == "Decisions" || name == "Issues"
			if keep {
				selected = append(selected, line)
			}
			continue
		}
		if keep {
			selected = append(selected, line)
		}
	}
	body := strings.TrimSpace(stripLinks(strings.Join(selected, "\n")))
	if len(compatible) > 0 && compatible[0] {
		fields, _ := workspace.ReadDocument(receipt)
		label := map[string]string{"needs-you": "要你拍板", "your-todo": "要你动手", "review": "做完了，待验收"}[fields["status"]]
		if label != "" {
			body = "**" + label + "** · " + fields["updated"] + "\n\n" + body
		}
	}
	return noteHTML(title(id), body+"\n\n## "+heading(lang)+"\n"+hint(lang, compatible...))
}
func newNote(lang string, compatible ...bool) string {
	if len(compatible) > 0 && compatible[0] && lang == "zh" {
		return noteHTML(newTitle(lang), "在下面写一条新委托，最后一行写「发出」就派发。")
	}
	return noteHTML(newTitle(lang), hint(lang))
}
func receivedNote(id, answer, lang string, compatible ...bool) string {
	if len(compatible) > 0 && compatible[0] && lang == "zh" {
		return noteHTML(title(id), "**已收到** · "+time.Now().Format("2006-01-02 15:04")+"\n\n"+answer+"\n\n跑完，新的结果会换到这里。")
	}
	return noteHTML(title(id), sentTitle(lang)+"\n\n"+answer)
}
func hashPlain(note string) string { return digest(note) }

func sentText(plain, after string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(plain, "\uFFFC", ""), "\n")
	start := 1
	if after != "" {
		start = -1
		for i, line := range lines {
			if strings.TrimSpace(line) == after {
				start = i + 1
			}
		}
		if start < 0 {
			return "", false
		}
	}
	rest := make([]string, 0, len(lines)-start)
	for _, line := range lines[start:] {
		if line == sendHintZH || line == sendHintEN || line == boxSendHint || line == "在下面写一条新委托，最后一行写「发出」就派发。" || strings.HasPrefix(line, "回执：") || strings.HasPrefix(line, "已收到：") || strings.HasPrefix(line, "Received:") {
			continue
		}
		rest = append(rest, line)
	}
	for len(rest) > 0 && strings.TrimSpace(rest[len(rest)-1]) == "" {
		rest = rest[:len(rest)-1]
	}
	if len(rest) == 0 {
		return "", false
	}
	last := strings.Trim(strings.TrimSpace(rest[len(rest)-1]), "。.!！ ")
	if last != sendWord && last != "send" {
		return "", false
	}
	return strings.TrimSpace(strings.Join(rest[:len(rest)-1], "\n")), true
}
func hasDraft(plain, after string) bool {
	lines := strings.Split(strings.ReplaceAll(plain, "\uFFFC", "[image]"), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == after {
			for _, rest := range lines[i+1:] {
				v := strings.TrimSpace(rest)
				if v != "" && v != sendHintZH && v != sendHintEN && v != boxSendHint {
					return true
				}
			}
		}
	}
	return false
}
func fileBody(path string) (string, error) { data, err := os.ReadFile(path); return string(data), err }
func noteMap(notes []Note) map[string]Note {
	out := map[string]Note{}
	for _, n := range notes {
		out[n.ID] = n
	}
	return out
}

func syncPass(ctx context.Context, p workspace.Paths, cfg settings.Config, client Client, state *phoneState) error {
	notes, err := client.List(ctx)
	if err != nil {
		return err
	}
	byID := noteMap(notes)
	tasks, err := workspace.List(p)
	if err != nil {
		return err
	}
	put := []Put{}
	deletes := []string{}
	if state.New.Note == "" || byID[state.New.Note].ID == "" {
		put = append(put, Put{Key: newKey, HTML: newNote(cfg.Language, cfg.BoxMode())})
	} else {
		note := byID[state.New.Note]
		r := state.New
		if r.AwaitBaseline && !strings.Contains(note.Plain, sendWord) {
			r.Baseline = hashPlain(note.Plain)
			r.AwaitBaseline = false
			state.New = r
		}
		if note.Age >= quietSeconds {
			if body, ok := sentText(note.Plain, ""); ok && (body != "" || strings.Contains(note.Plain, "\uFFFC")) && !alreadyTaken(r, note.Plain) {
				images, err := extractImages(ctx, client, note.ID, filepath.Join(p.Root, "inbox"), "")
				if err != nil {
					return err
				}
				content := body
				if len(images) > 0 {
					for _, image := range images {
						content += "\n\n![photo](" + image + ")"
					}
				}
				name := fmt.Sprintf("phone-%s-%s.md", digest(note.ID)[:8], digest(content)[:8])
				if err = workspace.AtomicWrite(filepath.Join(p.Root, "inbox", name), []byte(content+"\n"), 0600); err != nil {
					return err
				}
				r.Taken = hashPlain(note.Plain)
				r.LegacyTaken = ""
				r.AwaitBaseline = true
				state.New = r
				if err = saveState(filepath.Join(p.Root, ".state", "phone.json"), *state); err != nil {
					return err
				}
				put = append(put, Put{Key: newKey, ID: note.ID, HTML: noteHTML(newTitle(cfg.Language), sentTitle(cfg.Language)+": "+name+"\n\n"+hint(cfg.Language))})
			}
		}
	}
	active := map[string]bool{}
	for _, task := range tasks {
		r := state.Items[task.ID]
		existing := r.Note != "" && byID[r.Note].ID != ""
		if task.Status != "needs-you" && task.Status != "your-todo" && task.Status != "review" {
			if existing && task.Status == "running" && r.SentReceipt != "" {
				active[task.ID] = true
				continue
			}
			if existing && (byID[r.Note].Age < quietSeconds || hasDraft(byID[r.Note].Plain, heading(cfg.Language)) || r.Baseline != "" && hashPlain(byID[r.Note].Plain) != r.Baseline) {
				active[task.ID] = true
				continue
			}
			if existing {
				deletes = append(deletes, r.Note)
			}
			delete(state.Items, task.ID)
			continue
		}
		active[task.ID] = true
		receipt, err := fileBody(filepath.Join(task.Path, "receipt.md"))
		if err != nil {
			return err
		}
		title := task.ID
		if task.Meta.Title != "" {
			title = task.Meta.Title
		}
		desired := noteForTask(title, receipt, cfg.Language, cfg.BoxMode())
		if !existing {
			put = append(put, Put{Key: task.ID, HTML: desired})
			state.Items[task.ID] = record{AwaitBaseline: true, SentReceipt: digest(receipt)}
			continue
		}
		note := byID[r.Note]
		if r.AwaitBaseline {
			r.Baseline = hashPlain(note.Plain)
			r.AwaitBaseline = false
			state.Items[task.ID] = r
		}
		if note.Age < quietSeconds {
			continue
		}
		if answer, ok := sentText(note.Plain, heading(cfg.Language)); ok && (answer != "" || strings.Contains(note.Plain, "\uFFFC")) && !alreadyTaken(r, note.Plain) {
			if _, pending := workspace.SplitAnswer(receipt); strings.TrimSpace(pending) != "" {
				slog.Warn("phone reply conflict", "task", task.ID, "reason", "local reply pending")
				continue
			}
			images, err := extractImages(ctx, client, note.ID, filepath.Join(task.Path, "attachments"), heading(cfg.Language))
			if err != nil {
				return err
			}
			if len(images) > 0 {
				for _, image := range images {
					answer += "\n\n![photo](attachments/" + image + ")"
				}
			}
			current, err := fileBody(filepath.Join(task.Path, "receipt.md"))
			if err != nil {
				return err
			}
			if current != receipt {
				slog.Warn("phone reply conflict", "task", task.ID, "reason", "receipt changed during sync")
				continue
			}
			if err = workspace.QueueReply(task.Path, answer); err != nil {
				return err
			}
			r.Taken = hashPlain(note.Plain)
			r.LegacyTaken = ""
			r.SentReceipt = digest(receipt)
			r.AwaitBaseline = true
			state.Items[task.ID] = r
			if err = saveState(filepath.Join(p.Root, ".state", "phone.json"), *state); err != nil {
				return err
			}
			put = append(put, Put{Key: task.ID, ID: note.ID, HTML: receivedNote(title, answer, cfg.Language, cfg.BoxMode())})
			slog.Info("phone answer", "task", task.ID, "images", len(images))
			continue
		}
		// A user edit to the phone note, whether or not it is a send, wins over automatic refresh.
		if hasDraft(note.Plain, heading(cfg.Language)) || r.Baseline != "" && hashPlain(note.Plain) != r.Baseline {
			continue
		}
		if r.SentReceipt != "" && r.SentReceipt == digest(receipt) {
			continue
		}
		if r.Baseline == "" {
			continue
		}
		// Avoid needless Notes writes: the generated source hash changes only when the receipt changes.
		if r.SentReceipt != digest(receipt) {
			put = append(put, Put{Key: task.ID, ID: note.ID, HTML: desired})
			r.SentReceipt = digest(receipt)
			r.AwaitBaseline = true
			state.Items[task.ID] = r
		}
	}
	for id, r := range state.Items {
		if !active[id] {
			if r.Note != "" && byID[r.Note].ID != "" && byID[r.Note].Age >= quietSeconds && !hasDraft(byID[r.Note].Plain, heading(cfg.Language)) && (r.Baseline == "" || hashPlain(byID[r.Note].Plain) == r.Baseline) {
				deletes = append(deletes, r.Note)
				delete(state.Items, id)
			}
		}
	}
	if len(put) == 0 && len(deletes) == 0 {
		return nil
	}
	made, err := client.Apply(ctx, put, deletes)
	if err != nil {
		return err
	}
	for _, write := range put {
		if write.ID != "" {
			continue
		}
		if id := made[write.Key]; id != "" {
			if write.Key == newKey {
				r := state.New
				r.Note = id
				r.AwaitBaseline = true
				state.New = r
			} else {
				r := state.Items[write.Key]
				r.Note = id
				r.AwaitBaseline = true
				state.Items[write.Key] = r
			}
		}
	}
	slog.Info("phone sync", "put", len(put), "delete", len(deletes))
	return saveState(filepath.Join(p.Root, ".state", "phone.json"), *state)
}

func extractImages(ctx context.Context, client Client, id, dir, after string) ([]string, error) {
	body, err := client.Body(ctx, id)
	if err != nil {
		return nil, err
	}
	if after != "" {
		mark := "<h2>" + html.EscapeString(after) + "</h2>"
		index := strings.LastIndex(body, mark)
		if index < 0 {
			return nil, nil
		}
		body = body[index+len(mark):]
	}
	matches := imageRE.FindAllStringSubmatch(body, -1)
	if len(matches) > 10 {
		return nil, errors.New("phone note has too many images")
	}
	if strings.Contains(strings.ToLower(body), "<img") && len(matches) == 0 {
		return nil, errors.New("phone image data unavailable")
	}
	names := []string{}
	for _, m := range matches {
		raw := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, m[2])
		if len(raw) > 14_000_000 {
			return nil, errors.New("phone image too large")
		}
		data, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, err
		}
		ext := m[1]
		if ext == "jpeg" {
			ext = "jpg"
		}
		if ext == "heif" {
			ext = "heic"
		}
		sum := sha256.Sum256(data)
		name := "phone-" + hex.EncodeToString(sum[:8]) + "." + ext
		file := filepath.Join(dir, name)
		if err = os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if existing, readErr := os.ReadFile(file); readErr == nil {
			if !strings.EqualFold(digest(string(existing)), digest(string(data))) {
				return nil, fmt.Errorf("phone image name collision: %s", name)
			}
		} else if os.IsNotExist(readErr) {
			if err = workspace.AtomicWrite(file, data, 0600); err != nil {
				return nil, err
			}
		} else {
			return nil, readErr
		}
		if ext == "heic" {
			jpg := strings.TrimSuffix(file, ".heic") + ".jpg"
			cmd := exec.CommandContext(ctx, "sips", "-s", "format", "jpeg", file, "--out", jpg)
			if out, runErr := cmd.CombinedOutput(); runErr != nil {
				return nil, fmt.Errorf("convert HEIC: %w: %s", runErr, out)
			}
			name = filepath.Base(jpg)
		}
		names = append(names, name)
	}
	return names, nil
}
