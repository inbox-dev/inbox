package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/executor"
)

func TestProgressLogNewestFirstAndVerbatimMultiLine(t *testing.T) {
	task := t.TempDir()
	if err := os.MkdirAll(filepath.Join(task, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeProgressLog(task, []string{"first event", "second event"}); err != nil {
		t.Fatal(err)
	}
	multiline := "assistant:\nline 1\n| col1 | col2 |\n```go\nfmt.Println(\"ok\")\n```"
	if err := writeProgressLog(task, []string{multiline}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(task, ".run", "progress.log"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	idxMulti := strings.Index(text, "assistant:")
	idxSecond := strings.Index(text, "second event")
	idxFirst := strings.Index(text, "first event")
	if idxMulti < 0 || idxSecond < 0 || idxFirst < 0 {
		t.Fatalf("missing expected entries:\n%s", text)
	}
	if idxMulti >= idxSecond || idxSecond >= idxFirst {
		t.Fatalf("expected newest-first ordering (assistant < second < first):\n%s", text)
	}
	if !strings.Contains(text, "\n| col1 | col2 |\n```go\nfmt.Println(\"ok\")\n```") {
		t.Fatalf("multiline verbatim formatting was altered:\n%s", text)
	}
}

func TestExtractProgressEventsAgyRichVerbatim(t *testing.T) {
	st := newProgressState()
	lines := []string{
		`{"event":"step_update","step_update":{"step_index":1,"step_type":"tool","state":"ACTIVE","tool_info":{"name":"read_file","parameters":{"Path":"/a/b/c/internal/runner/receipt.go","StartLine":10,"EndLine":40}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"step_type":"tool","state":"ACTIVE","tool_info":{"name":"run_command","parameters":{"toolSummary":"Run unit tests","CommandLine":"go test ./..."}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"step_type":"tool","state":"DONE","duration_seconds":6.2,"tool_info":{"name":"run_command","output":"Command exited with code 1\nFAIL"}}}`,
		`{"event":"step_update","step_update":{"step_index":3,"step_type":"agent_response","state":"ACTIVE","text_delta":"Hello "}}`,
		`{"event":"step_update","step_update":{"step_index":3,"step_type":"agent_response","state":"DONE","text_delta":"world\nsecond line"}}`,
		`{"event":"result","result":{"status":"SUCCESS","duration_seconds":12.5,"response":"Hello world\nsecond line","usage":{"input_tokens":1500,"cache_read_tokens":20000,"output_tokens":450}}}`,
	}
	var allEntries, allChat []string
	for _, line := range lines {
		e, c := extractProgressEvents("agy", []byte(line), executor.TurnState{}, st)
		allEntries = append(allEntries, e...)
		allChat = append(allChat, c...)
	}
	joined := strings.Join(allEntries, "\n---\n")
	for _, want := range []string{
		"read_file · c/internal/runner/receipt.go:10-40",
		"run_command · Run unit tests — go test ./...",
		"[failed 6.2s]: exit 1",
		"assistant:\nHello world\nsecond line",
		"round finished · agy (12.5s · in 1.5k / cache 20.0k / out 450)",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in agy entries:\n%s", want, joined)
		}
	}
	if len(allChat) != 1 || allChat[0] != "Hello world\nsecond line" {
		t.Fatalf("expected assistant response once without result duplication: %#v", allChat)
	}
}

func TestExtractProgressEventsCodexAndPiAndSecretRedaction(t *testing.T) {
	codexState := newProgressState()
	codexLines := []string{
		`{"type":"item.completed","item":{"type":"reasoning","text":"checking config file"}}`,
		`{"type":"item.started","item":{"id":"c1","type":"command_execution","command":"curl -H 'Authorization: Bearer secret123456' https://example.com"}}`,
		`{"type":"item.completed","item":{"id":"c1","type":"command_execution","command":"curl ...","exit_code":22,"aggregated_output":"401 Unauthorized"}}`,
		`{"type":"item.completed","item":{"type":"file_change","changes":[{"path":"internal/runner/receipt.go","kind":"update"}]}}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"All done with api_key=topsecretvalue"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":500,"cached_input_tokens":1200,"output_tokens":80}}`,
	}
	var got []string
	for _, line := range codexLines {
		e, _ := extractProgressEvents("codex", []byte(line), executor.TurnState{}, codexState)
		got = append(got, e...)
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"reasoning: checking config file",
		"Authorization: Bearer ***",
		"command_execution [exit 22]",
		"401 Unauthorized",
		"file_change · update internal/runner/receipt.go",
		"assistant: All done with api_key=***",
		"round finished · codex (in 500 / cache 1.2k / out 80)",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in codex entries:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "secret123456") || strings.Contains(joined, "topsecretvalue") {
		t.Fatalf("secret leaked into progress entries:\n%s", joined)
	}

	piState := newProgressState()
	piEntries, _ := extractProgressEvents("pi", []byte(`{"type":"tool_execution_start","toolName":"bash","args":{"cmd":"ls -la"}}`), executor.TurnState{}, piState)
	if len(piEntries) != 1 || !strings.Contains(piEntries[0], "bash") || !strings.Contains(piEntries[0], "ls -la") {
		t.Fatalf("unexpected pi tool entry: %#v", piEntries)
	}
}

func TestExtractProgressEventsNoTruncation(t *testing.T) {
	longCmd := "echo " + strings.Repeat("x", 1200) + " TAIL_MARKER"
	longErr := "error: " + strings.Repeat("e", 500) + " ERR_TAIL"

	agyState := newProgressState()
	agyLines := []string{
		`{"event":"step_update","step_update":{"step_index":1,"step_type":"tool","state":"ACTIVE","tool_info":{"name":"run_command","parameters":{"toolSummary":"Long command","CommandLine":"` + longCmd + `"}}}}`,
		`{"event":"step_update","step_update":{"step_index":1,"step_type":"tool","state":"DONE","duration_seconds":1.2,"tool_info":{"name":"run_command","output":"` + longErr + `"}}}`,
	}
	var agyEntries []string
	for _, line := range agyLines {
		e, _ := extractProgressEvents("agy", []byte(line), executor.TurnState{}, agyState)
		agyEntries = append(agyEntries, e...)
	}
	agyJoined := strings.Join(agyEntries, "\n")
	if !strings.Contains(agyJoined, "TAIL_MARKER") || !strings.Contains(agyJoined, "ERR_TAIL") || strings.Contains(agyJoined, "…") {
		t.Fatalf("agy progress entry was truncated:\n%s", agyJoined)
	}

	codexState := newProgressState()
	codexCmdLine := `{"type":"item.started","item":{"id":"c1","type":"command_execution","command":"` + longCmd + `"}}`
	codexMcpLine := `{"type":"item.started","item":{"id":"m1","type":"mcp_tool_call","server":"srv","tool":"call","arguments":{"body":"` + strings.Repeat("m", 800) + ` MCP_TAIL"}}}`
	var codexEntries []string
	for _, line := range []string{codexCmdLine, codexMcpLine} {
		e, _ := extractProgressEvents("codex", []byte(line), executor.TurnState{}, codexState)
		codexEntries = append(codexEntries, e...)
	}
	codexJoined := strings.Join(codexEntries, "\n")
	if !strings.Contains(codexJoined, "TAIL_MARKER") || !strings.Contains(codexJoined, "MCP_TAIL") || strings.Contains(codexJoined, "…") {
		t.Fatalf("codex progress entry was truncated:\n%s", codexJoined)
	}

	piState := newProgressState()
	piEntries, _ := extractProgressEvents("pi", []byte(`{"type":"tool_execution_start","toolName":"bash","args":{"cmd":"`+longCmd+`"}}`), executor.TurnState{}, piState)
	if len(piEntries) != 1 || !strings.Contains(piEntries[0], "TAIL_MARKER") || strings.Contains(piEntries[0], "…") {
		t.Fatalf("pi progress entry was truncated: %#v", piEntries)
	}

	grokState := newProgressState()
	grokEntries, _ := extractProgressEvents("grok", []byte(`{"type":"tool_use","data":{"name":"bash","input":{"cmd":"`+longCmd+`"}}}`), executor.TurnState{}, grokState)
	if len(grokEntries) != 1 || !strings.Contains(grokEntries[0], "TAIL_MARKER") || strings.Contains(grokEntries[0], "…") {
		t.Fatalf("grok progress entry was truncated: %#v", grokEntries)
	}
}

func TestRedactSecretsMasksCredentialsWhileKeepingIdentifiers(t *testing.T) {
	cases := []struct {
		input string
		hide  string
	}{
		{"AWS_ACCESS_KEY_ID=AKIA1234567890123456", "AKIA1234567890123456"},
		{"token glpat-exampletoken123456", "glpat-exampletoken123456"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJl", "eyJhbGciOiJIUzI1NiJ9"},
		{"api_key=supersecretvalue", "supersecretvalue"},
		{"Authorization: Bearer bearer_secret_token_99", "bearer_secret_token_99"},
	}
	for _, tc := range cases {
		got := redactSecrets(tc.input)
		if strings.Contains(got, tc.hide) {
			t.Fatalf("credential leaked from redactSecrets(%q): %q", tc.input, got)
		}
	}
	plain := "commit 1234567890abcdef1234567890abcdef12345678 uuid 550e8400-e29b-41d4-a716-446655440000"
	if got := redactSecrets(plain); got != plain {
		t.Fatalf("non-secret identifiers altered: %q", got)
	}
}
