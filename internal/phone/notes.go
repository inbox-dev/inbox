package phone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Note is the subset of an Apple Note needed to protect edits and detect the send marker.
type Note struct {
	ID    string  `json:"id"`
	Plain string  `json:"plain"`
	Age   float64 `json:"age"`
}
type Put struct {
	Key  string `json:"key"`
	ID   string `json:"id,omitempty"`
	HTML string `json:"html"`
}
type Client interface {
	List(context.Context) ([]Note, error)
	Body(context.Context, string) (string, error)
	Apply(context.Context, []Put, []string) (map[string]string, error)
}

type appleClient struct{ account, folder string }

const notesJS = `
function run(argv) {
  const req = JSON.parse(argv[0]);
  const Notes = Application("Notes");
  const acc = Notes.accounts.byName(req.account);
  if (!acc.folders.name().includes(req.folder)) acc.folders.push(Notes.Folder({name: req.folder}));
  const folder = acc.folders.byName(req.folder);
  if (req.op === "list") {
    const ids = folder.notes.id(), plains = folder.notes.plaintext(), mods = folder.notes.modificationDate();
    const now = Date.now();
    return JSON.stringify(ids.map((id,i) => ({id:id, plain:plains[i] || "", age:mods[i] ? (now-mods[i].getTime())/1000 : 0})));
  }
  if (req.op === "body") return JSON.stringify(Notes.notes.byId(req.id).body());
  if (req.op === "apply") {
    const made = {};
    for (const p of req.put) {
      if (p.id) Notes.notes.byId(p.id).body = p.html;
      else { const n = Notes.Note({body:p.html}); folder.notes.push(n); made[p.key] = n.id(); }
    }
    for (const id of req.delete) { try { Notes.delete(Notes.notes.byId(id)); } catch (e) {} }
    return JSON.stringify(made);
  }
}
`

func (c appleClient) call(ctx context.Context, request map[string]any, target any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request["account"], request["folder"] = c.account, c.folder
	data, _ := json.Marshal(request)
	// Keep background launch non-intrusive: a closed Notes app must not steal focus.
	if err := exec.CommandContext(ctx, "pgrep", "-xq", "Notes").Run(); err != nil {
		if err := exec.CommandContext(ctx, "open", "-g", "-j", "-a", "Notes").Run(); err != nil {
			return fmt.Errorf("start Notes in background: %w", err)
		}
	}
	cmd := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", notesJS, string(data))
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("apple notes %v failed: %s", request["op"], string(exitErr.Stderr))
		}
		return fmt.Errorf("apple notes %v: %w", request["op"], err)
	}
	if err = json.Unmarshal(out, target); err != nil {
		return fmt.Errorf("apple notes %v JSON: %w", request["op"], err)
	}
	return nil
}
func (c appleClient) List(ctx context.Context) ([]Note, error) {
	var notes []Note
	err := c.call(ctx, map[string]any{"op": "list"}, &notes)
	return notes, err
}
func (c appleClient) Body(ctx context.Context, id string) (string, error) {
	var body string
	err := c.call(ctx, map[string]any{"op": "body", "id": id}, &body)
	return body, err
}
func (c appleClient) Apply(ctx context.Context, put []Put, delete []string) (map[string]string, error) {
	var made map[string]string
	err := c.call(ctx, map[string]any{"op": "apply", "put": put, "delete": delete}, &made)
	return made, err
}
