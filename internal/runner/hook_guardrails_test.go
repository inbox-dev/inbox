package runner

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestPreToolGuardrailsBlocksDirectReceiptEditAndRawGoBuild(t *testing.T) {
	ws := t.TempDir()
	p := workspace.New(ws)
	taskDir := filepath.Join(ws, ".inbox", "tasks", "demo-task")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_WORKSPACE", ws)
	t.Setenv("INBOX_LANGUAGE", "zh")

	cases := []struct {
		name      string
		payload   string
		wantDeny  bool
		wantSubst string
	}{
		{
			name:      "block direct write_file to TASK/receipt.md",
			payload:   `{"toolCall":{"name":"write_file","args":{"Path":"` + filepath.ToSlash(filepath.Join(taskDir, "receipt.md")) + `"}}}`,
			wantDeny:  true,
			wantSubst: "next-receipt.md",
		},
		{
			name:     "allow write_file to TASK/.run/next-receipt.md",
			payload:  `{"toolCall":{"name":"write_file","args":{"Path":"` + filepath.ToSlash(filepath.Join(taskDir, ".run", "next-receipt.md")) + `"}}}`,
			wantDeny: false,
		},
		{
			name:      "block raw go build targeting .inbox/state/bin/inbox",
			payload:   `{"toolCall":{"name":"run_command","args":{"CommandLine":"go build -o /Users/me/inbox/.inbox/state/bin/inbox ./cmd/inbox"}}}`,
			wantDeny:  true,
			wantSubst: "deploy-local.sh",
		},
		{
			name:     "allow normal go build",
			payload:  `{"toolCall":{"name":"run_command","args":{"CommandLine":"go build ./..."}}}`,
			wantDeny: false,
		},
		{
			name:     "allow deploy-local.sh",
			payload:  `{"toolCall":{"name":"run_command","args":{"CommandLine":"sh scripts/deploy-local.sh --workspace /Users/me/inbox"}}}`,
			wantDeny: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := HandleHook(p, "pre-tool-use", strings.NewReader(tc.payload), &out); err != nil {
				t.Fatalf("HandleHook error: %v", err)
			}
			var resp struct {
				Decision string `json:"decision"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response %q: %v", out.String(), err)
			}
			if tc.wantDeny {
				if resp.Decision != "deny" {
					t.Fatalf("expected deny, got %+v", resp)
				}
				if !strings.Contains(resp.Reason, tc.wantSubst) {
					t.Fatalf("expected reason containing %q, got %q", tc.wantSubst, resp.Reason)
				}
			} else if resp.Decision != "allow" {
				t.Fatalf("expected allow, got %+v", resp)
			}
		})
	}
}

func TestStopHookRejectsInvalidHandoffLinks(t *testing.T) {
	ws := t.TempDir()
	p := workspace.New(ws)
	taskDir := filepath.Join(ws, ".inbox", "tasks", "link-task")
	draft := filepath.Join(taskDir, ".run", "next-receipt.md")
	if err := os.MkdirAll(filepath.Dir(draft), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_WORKSPACE", ws)
	t.Setenv("INBOX_LANGUAGE", "zh")

	base := "---\nstatus: review\n---\n## 结论\n\n已完成。\n\n## 产物\n\n%s\n\n## 你的答复\n"

	// 1. Rejects multi-level relative link
	if err := os.WriteFile(draft, []byte(strings.ReplaceAll(base, "%s", "- [a](../../../projects/inbox/INDEX.md)")), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := HandleHook(p, "stop", strings.NewReader(`{}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"continue"`) {
		t.Fatalf("expected continue on relative link, got %s", out.String())
	}

	// 2. Rejects workspace-internal file:// link
	wsFileURI := "file://" + filepath.ToSlash(ws) + "/projects/inbox/INDEX.md"
	if err := os.WriteFile(draft, []byte(strings.ReplaceAll(base, "%s", "- [a]("+wsFileURI+")")), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := HandleHook(p, "stop", strings.NewReader(`{}`), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"decision":"continue"`) {
		t.Fatalf("expected continue on workspace file:// link, got %s", out.String())
	}

	// 3. Allows workspace-root / link and ignores links inside fenced code blocks
	valid := "- [a](/projects/inbox/INDEX.md)\n\n```md\n- [example](../../../ignored.md)\n```"
	if err := os.WriteFile(draft, []byte(strings.ReplaceAll(base, "%s", valid)), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := HandleHook(p, "stop", strings.NewReader(`{}`), &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected empty pass-through on valid links, got %s", out.String())
	}
}

func TestDaemonProvenanceBidirectionalLinks(t *testing.T) {
	ws := t.TempDir()
	parentDir := filepath.Join(ws, ".inbox", "tasks", "parent-1")
	childDir := filepath.Join(ws, ".inbox", "tasks", "child-1")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(childDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childDir, "request.md"), []byte("---\nproject: inbox\n---\nAudit hook guardrails and progressive disclosure\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childDir, "receipt.md"), []byte("---\nstatus: closed\n---\n## 摘要\n\n完成\n\n## 回复\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childDir, ".run", "chat.md"), []byte("# chat\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RecordSubtask(parentDir, "child-1"); err != nil {
		t.Fatal(err)
	}

	// Parent -> Child includes receipt link, chat.md link, and request excerpt.
	parentSubtasks := formatSubtasksSection(parentDir, "zh")
	for _, want := range []string{
		"[child-1](/.inbox/tasks/child-1/receipt.md)",
		"[chat.md](/.inbox/tasks/child-1/.run/chat.md)",
		"Audit hook guardrails and progressive disclosure",
	} {
		if !strings.Contains(parentSubtasks, want) {
			t.Fatalf("expected parent subtasks section to contain %q, got:\n%s", want, parentSubtasks)
		}
	}

	// Child -> Parent includes automatic back-link in ## Session.
	parentLineZH := formatParentTaskLine(childDir, "parent-1", "zh")
	if parentLineZH != "- 父任务：[parent-1](/.inbox/tasks/parent-1/receipt.md)\n" {
		t.Fatalf("unexpected zh parent link: %q", parentLineZH)
	}
	parentLineEN := formatParentTaskLine(childDir, "parent-1", "en")
	if parentLineEN != "- Parent task: [parent-1](/.inbox/tasks/parent-1/receipt.md)\n" {
		t.Fatalf("unexpected en parent link: %q", parentLineEN)
	}
}
