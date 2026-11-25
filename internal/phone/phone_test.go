package phone

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type fakeClient struct {
	notes   map[string]Note
	bodies  map[string]string
	next    int
	puts    int
	deletes int
}

func (f *fakeClient) List(context.Context) ([]Note, error) {
	out := []Note{}
	for _, n := range f.notes {
		out = append(out, n)
	}
	return out, nil
}
func (f *fakeClient) Body(_ context.Context, id string) (string, error) { return f.bodies[id], nil }
func (f *fakeClient) Apply(_ context.Context, put []Put, remove []string) (map[string]string, error) {
	made := map[string]string{}
	for _, p := range put {
		id := p.ID
		if id == "" {
			f.next++
			id = "note-" + string(rune('a'+f.next))
			made[p.Key] = id
		}
		f.notes[id] = Note{ID: id, Plain: plainHTML(p.HTML), Age: 20}
		f.bodies[id] = p.HTML
		f.puts++
	}
	for _, id := range remove {
		delete(f.notes, id)
		f.deletes++
	}
	return made, nil
}

var tagRE = regexp.MustCompile(`<[^>]*>`)

func plainHTML(s string) string {
	s = strings.ReplaceAll(s, "</h1>", "\n")
	s = strings.ReplaceAll(s, "</h2>", "\n")
	s = strings.ReplaceAll(s, "</div>", "\n")
	s = tagRE.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func TestPhoneSyncPreservesDraftsAndSendsOnce(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	id := "task-one"
	dir := p.Task(id)
	if err := os.MkdirAll(filepath.Join(dir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	original := workspace.Receipt("needs-you", "zh", "待决定")
	receipt := filepath.Join(dir, "receipt.md")
	if err := os.WriteFile(receipt, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Phone.Enabled = true
	f := &fakeClient{notes: map[string]Note{}, bodies: map[string]string{}}
	state := phoneState{Items: map[string]record{}}
	ctx := context.Background()
	if err := syncPass(ctx, p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	noteID := state.Items[id].Note
	if noteID == "" || state.New.Note == "" {
		t.Fatalf("notes were not created: %+v", state)
	}
	if err := syncPass(ctx, p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	initialWrites := f.puts
	note := f.notes[noteID]
	note.Plain += "\nunsent words"
	f.notes[noteID] = note
	if err := syncPass(ctx, p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	if f.puts != initialWrites {
		t.Fatal("unsent phone draft was overwritten")
	}
	if err := os.WriteFile(receipt, []byte(original+"\nlocal pending\n"), 0600); err != nil {
		t.Fatal(err)
	}
	note.Plain = id + "\n你的答复\nremote answer\n发出"
	f.notes[noteID] = note
	if err := syncPass(ctx, p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(receipt)
	if strings.Contains(string(raw), "remote answer") {
		t.Fatal("phone overwrote a local reply")
	}
	if err := os.WriteFile(receipt, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	image := base64.StdEncoding.EncodeToString([]byte("png bytes"))
	f.bodies[noteID] = "<h2>你的答复</h2><div>remote answer</div><img src=\"data:image/png;base64," + image + "\">"
	if err := syncPass(ctx, p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(receipt)
	if string(raw) != original {
		t.Fatalf("phone changed receipt: %s", raw)
	}
	inbox := filepath.Join(dir, ".run", "reply-inbox")
	queued, err := os.ReadDir(inbox)
	if err != nil || len(queued) != 1 {
		t.Fatalf("expected one queued reply: %v, %v", queued, err)
	}
	queuedText, err := os.ReadFile(filepath.Join(inbox, queued[0].Name()))
	if err != nil || !strings.Contains(string(queuedText), "remote answer") || !strings.Contains(string(queuedText), "![photo](attachments/phone-") {
		t.Fatalf("missing queued answer/image: %s, %v", queuedText, err)
	}
	if err := syncPass(ctx, p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	queued, err = os.ReadDir(inbox)
	if err != nil || len(queued) != 1 {
		t.Fatal("phone answer resent")
	}
	var persisted phoneState
	data, err := os.ReadFile(filepath.Join(root, ".state", "phone.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Items[id].Taken == "" {
		t.Fatal("missing idempotency marker")
	}
}

func TestPhoneNewRequestAndDisabled(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	f := &fakeClient{notes: map[string]Note{}, bodies: map[string]string{}}
	if err := SyncWithClient(context.Background(), p, cfg, f); err != nil {
		t.Fatal(err)
	}
	if f.puts != 0 {
		t.Fatal("disabled phone called Notes")
	}
	cfg.Phone.Enabled = true
	state := phoneState{Items: map[string]record{}}
	if err := syncPass(context.Background(), p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	id := state.New.Note
	n := f.notes[id]
	n.Plain = "新委托\n调查一次错误\n发出"
	f.notes[id] = n
	if err := syncPass(context.Background(), p, cfg, f, &state); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(root, "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("expected one intake file, got %d", len(files))
	}
	data, err := os.ReadFile(filepath.Join(root, "inbox", files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "调查一次错误" {
		t.Fatalf("bad intake: %q", data)
	}
}
