package internal_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(wd)
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("failed to locate repo root from %s: %v", wd, err)
	}
	return root
}

func walkNonTestGoFiles(t *testing.T, root string, dirs ...string) []string {
	t.Helper()
	var files []string
	for _, dir := range dirs {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), ".go") && !strings.HasSuffix(d.Name(), "_test.go") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return files
}

func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func TestArchGoModZeroExternalDeps(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "require ") || trimmed == "require (" {
			t.Fatalf("go.mod must stay zero external dependencies; found %q", trimmed)
		}
	}
}

func TestArchNoVendorPreviewModelsInSource(t *testing.T) {
	root := repoRoot(t)
	forbidden := regexp.MustCompile(`(?i)(?:gemini-[0-9]|gpt-[0-9]|claude-[0-9]|deepseek-)`)
	fset := token.NewFileSet()
	for _, path := range walkNonTestGoFiles(t, root, "cmd", "internal") {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if forbidden.MatchString(val) {
				pos := fset.Position(lit.Pos())
				t.Errorf("%s:%d hardcodes vendor/preview model literal %q; configure models in settings/config.json instead", relPath(root, path), pos.Line, val)
			}
			return true
		})
	}
}

func TestArchNoEditorSpecificURIsInCore(t *testing.T) {
	root := repoRoot(t)
	// Legacy inbound/read-only parsers that normalize historical links are explicitly listed.
	allowedParsers := map[string]bool{
		"internal/plugins/dreaming/types.go": true,
		"internal/runner/naming_text.go":     true,
		"internal/phone/phone.go":            true,
	}
	fset := token.NewFileSet()
	for _, path := range walkNonTestGoFiles(t, root, "cmd", "internal") {
		rel := relPath(root, path)
		if allowedParsers[rel] {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if strings.Contains(strings.ToLower(lit.Value), "vscode://") {
				pos := fset.Position(lit.Pos())
				t.Errorf("%s:%d references editor-specific URI scheme vscode://; core must remain editor-agnostic", rel, pos.Line)
			}
			return true
		})
	}
}

func TestArchNoNewEngineBranchesInCore(t *testing.T) {
	root := repoRoot(t)
	engines := map[string]bool{"agy": true, "codex": true, "grok": true, "pi": true}
	// Self-tightening ratchet: core packages outside internal/executor and
	// internal/capabilities must have zero hardcoded engine-name branches.
	maxBranchesByFile := map[string]int{}

	isEngineLit := func(expr ast.Expr) bool {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return false
		}
		val, err := strconv.Unquote(lit.Value)
		return err == nil && engines[val]
	}

	fset := token.NewFileSet()
	seen := map[string]int{}
	for _, path := range walkNonTestGoFiles(t, root, "cmd/inbox", "internal/runner", "internal/settings", "internal/workspace", "internal/api") {
		rel := relPath(root, path)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		count := 0
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BinaryExpr:
				if (node.Op == token.EQL || node.Op == token.NEQ) && (isEngineLit(node.X) || isEngineLit(node.Y)) {
					count++
				}
			case *ast.CaseClause:
				for _, expr := range node.List {
					if isEngineLit(expr) {
						count++
					}
				}
			}
			return true
		})
		if count > 0 {
			seen[rel] = count
		}
		limit := maxBranchesByFile[rel]
		if count > limit {
			t.Errorf("%s has %d engine-name branches (ratchet limit %d); move engine-specific behavior into internal/executor instead of adding patches", rel, count, limit)
		}
	}
	for rel, limit := range maxBranchesByFile {
		actual := seen[rel]
		if actual < limit {
			t.Errorf("ratchet can be tightened: %s now has %d engine-name branches (down from %d); lower maxBranchesByFile in internal/arch_test.go", rel, actual, limit)
		}
	}
}

func TestArchFileAndFunctionSizeRatchet(t *testing.T) {
	root := repoRoot(t)
	const (
		defaultMaxFileLines = 350
		defaultMaxFuncLines = 80
	)
	// Self-tightening ratchets for legacy files/functions that already exceed the
	// standard limits (350 lines/file, 80 lines/func). New files/functions must
	// stay within the defaults; legacy entries may only shrink.
	maxFileLines := map[string]int{
		"cmd/inbox/cmd_subtask.go":               394,
		"cmd/inbox/cmd_task.go":                  444,
		"internal/api/server.go":                 397,
		"internal/phone/phone.go":                512,
		"internal/plugins/dreaming/auditor.go":   719,
		"internal/plugins/dreaming/collector.go": 442,
		"internal/runner/classification.go":      402,
		"internal/runner/daemon.go":              469,
		"internal/runner/handoff.go":             393,
		"internal/runner/intake.go":              428,
		"internal/runner/lifecycle.go":           609,
		"internal/settings/config.go":            430,
		"internal/workspace/projects.go":         642,
		"internal/workspace/workspace.go":        570,
	}
	maxFuncLines := map[string]int{
		"cmd/inbox/cmd_config.go:setConfig":                            81,
		"cmd/inbox/cmd_init.go:initialize":                             138,
		"internal/api/links.go:ResolveLink":                            90,
		"internal/capabilities/codex.go:codexMCP":                      95,
		"internal/capabilities/json_engines.go:jsonMCP":                88,
		"internal/capabilities/sync.go:Sync":                           83,
		"internal/capabilities/sync.go:syncLocked":                     205,
		"internal/capabilities/windows_skills.go:publishWindowsSkills": 84,
		"internal/executor/agy/agy.go:ParseStreamLine":                 137,
		"internal/importer/codex.go:SyncWith":                          162,
		"internal/notice/notice.go:Send":                               111,
		"internal/phone/phone.go:syncPass":                             183,
		"internal/plugins/dreaming/auditor.go:AuditArtifacts":          253,
		"internal/plugins/dreaming/auditor.go:SoftArchiveGroups":       129,
		"internal/plugins/dreaming/collector.go:Collect":               138,
		"internal/plugins/dreaming/commit.go:Commit":                   108,
		"internal/plugins/dreaming/plugin.go:RunTool":                  167,
		"internal/plugins/dreaming/validator.go:Validate":              125,
		"internal/runner/attachments.go:copyAttachmentsWithCleanup":    131,
		"internal/runner/classification.go:classifyIntake":             82,
		"internal/runner/daemon.go:RunWithOptions":                     100,
		"internal/runner/dispatch.go:startWithOptions":                 81,
		"internal/runner/handoff.go:acceptReceipt":                     95,
		"internal/runner/handoff.go:finish":                            85,
		"internal/runner/harness_protocol.go:HandleHook":               100,
		"internal/runner/intake.go:createNamed":                        113,
		"internal/runner/intake.go:intakeSource":                       102,
		"internal/runner/lifecycle.go:setStatus":                       107,
		"internal/runner/lifecycle.go:task":                            121,
		"internal/runner/model_sync.go:syncTaskModel":                  122,
		"internal/runner/peer.go:peer":                                 97,
		"internal/runner/process_recovery.go:adoptProcess":             119,
		"internal/runner/schedules.go:schedule":                        110,
		"internal/service/service.go:Execute":                          93,
		"internal/settings/config.go:Validate":                         132,
		"internal/workspace/projects.go:syncProjectViews":              113,
		"internal/workspace/search.go:Search":                          123,
		"internal/workspace/views.go:syncWorkViews":                    106,
	}

	fset := token.NewFileSet()
	actualFiles := map[string]int{}
	actualFuncs := map[string]int{}

	for _, path := range walkNonTestGoFiles(t, root, "cmd", "internal") {
		rel := relPath(root, path)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Count(string(raw), "\n")
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			lines++
		}
		actualFiles[rel] = lines
		limit := defaultMaxFileLines
		if override, ok := maxFileLines[rel]; ok {
			limit = override
		}
		if lines > limit {
			t.Errorf("%s has %d lines (limit %d); split responsibilities instead of piling patches onto one file", rel, lines, limit)
		}

		file, err := parser.ParseFile(fset, path, raw, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnLines := fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line + 1
			key := rel + ":" + fn.Name.Name
			actualFuncs[key] = fnLines
			fnLimit := defaultMaxFuncLines
			if override, ok := maxFuncLines[key]; ok {
				fnLimit = override
			}
			if fnLines > fnLimit {
				t.Errorf("%s is %d lines (limit %d); extract focused helpers instead of growing long functions", key, fnLines, fnLimit)
			}
		}
	}

	for rel, limit := range maxFileLines {
		actual, ok := actualFiles[rel]
		if !ok || actual <= defaultMaxFileLines {
			t.Errorf("ratchet can be removed: %s now has %d lines (<= %d); delete from maxFileLines in internal/arch_test.go", rel, actual, defaultMaxFileLines)
		} else if actual < limit {
			t.Errorf("ratchet can be tightened: %s now has %d lines (down from %d); update maxFileLines in internal/arch_test.go", rel, actual, limit)
		}
	}
	for key, limit := range maxFuncLines {
		actual, ok := actualFuncs[key]
		if !ok || actual <= defaultMaxFuncLines {
			t.Errorf("ratchet can be removed: %s now has %d lines (<= %d); delete from maxFuncLines in internal/arch_test.go", key, actual, defaultMaxFuncLines)
		} else if actual < limit {
			t.Errorf("ratchet can be tightened: %s now has %d lines (down from %d); update maxFuncLines in internal/arch_test.go", key, actual, limit)
		}
	}
}

func TestArchNoDeadTestOnlyInternalCode(t *testing.T) {
	root := repoRoot(t)

	// 1. Every unexported top-level function in internal/runner must be called by
	// at least one non-test file in internal/runner (no test-only zombie helpers).
	runnerFiles := walkNonTestGoFiles(t, root, "internal/runner")
	fset := token.NewFileSet()
	declared := map[string]string{}
	refs := map[string]int{}
	declCount := map[string]int{}
	for _, path := range runnerFiles {
		rel := relPath(root, path)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			name := fn.Name.Name
			declCount[name]++
			if name == "init" || (len(name) > 0 && name[0] >= 'A' && name[0] <= 'Z') {
				continue
			}
			declared[name] = rel
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				refs[id.Name]++
			}
			return true
		})
	}
	for name, rel := range declared {
		if refs[name] <= declCount[name] {
			t.Errorf("%s declares unexported function %s() with 0 production references (dead/test-only code); delete it together with obsolete tests", rel, name)
		}
	}

	// 2. Every exported interface in internal/executor must be referenced in non-test production code.
	execFilePath := filepath.Join(root, "internal/executor/executor.go")
	execFile, err := parser.ParseFile(fset, execFilePath, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var interfaces []string
	for _, decl := range execFile.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			if _, isIface := ts.Type.(*ast.InterfaceType); isIface && ts.Name.IsExported() {
				interfaces = append(interfaces, ts.Name.Name)
			}
		}
	}
	allProd := walkNonTestGoFiles(t, root, "cmd", "internal")
	ifaceRefs := map[string]int{}
	for _, path := range allProd {
		if filepath.Clean(path) == filepath.Clean(execFilePath) {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				ifaceRefs[id.Name]++
			}
			return true
		})
	}
	for _, name := range interfaces {
		if ifaceRefs[name] == 0 {
			t.Errorf("internal/executor/executor.go exports unused interface %s with 0 production references; implement it or delete it", name)
		}
	}
}

func TestArchSingleTruthStatusAndReceiptWriters(t *testing.T) {
	root := repoRoot(t)
	canonicalTerms := map[string]bool{
		"running": true, "needs-you": true, "your-todo": true, "review": true, "later": true, "closed": true,
		"stop": true, "close": true, "now": true, "restore": true,
		"停": true, "关": true, "稍后": true,
	}
	fset := token.NewFileSet()
	for _, path := range walkNonTestGoFiles(t, root, "internal/runner", "cmd/inbox") {
		rel := relPath(root, path)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok || id.Name != "isOne" {
				return true
			}
			for _, arg := range call.Args[1:] {
				lit, ok := arg.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err == nil && canonicalTerms[val] {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d calls isOne with canonical status/command %q; use workspace.Is*Status or parseReplyCommand instead", rel, pos.Line, val)
					break
				}
			}
			return true
		})
	}

	// Restrict direct writes to receipt.md to the canonical receipt-writer modules.
	allowedReceiptWriters := map[string]bool{
		"cmd/inbox/cmd_init.go":        true, // welcome task seed during inbox init
		"internal/runner/handoff.go":   true,
		"internal/runner/intake.go":    true,
		"internal/runner/lifecycle.go": true,
		"internal/runner/receipt.go":   true,
	}
	for _, path := range walkNonTestGoFiles(t, root, "cmd", "internal") {
		rel := relPath(root, path)
		if allowedReceiptWriters[rel] {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "AtomicWrite" && sel.Sel.Name != "WriteFile") {
				return true
			}
			firstArg := ""
			ast.Inspect(call.Args[0], func(argNode ast.Node) bool {
				if lit, ok := argNode.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "receipt.md") {
					firstArg = lit.Value
				}
				return true
			})
			if firstArg != "" {
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d writes directly to receipt.md outside canonical receipt writers; route through runner handoff/lifecycle", rel, pos.Line)
			}
			return true
		})
	}
}

func TestArchAPITypesMatchTypeScriptSDK(t *testing.T) {
	root := repoRoot(t)
	goTypesPath := filepath.Join(root, "internal/api/types.go")
	tsTypesPath := filepath.Join(root, "clients/sdk/src/types.ts")

	fset := token.NewFileSet()
	goFile, err := parser.ParseFile(fset, goTypesPath, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	tsRaw, err := os.ReadFile(tsTypesPath)
	if err != nil {
		t.Fatal(err)
	}
	tsText := string(tsRaw)

	goToTS := map[string]string{
		"EndpointInfo":      "ApiEndpointInfo",
		"WorkspaceInfo":     "ApiWorkspaceInfo",
		"TaskPaths":         "ApiTaskPaths",
		"TaskSummary":       "ApiTaskSummary",
		"TaskDetail":        "ApiTaskDetail",
		"ReceiptView":       "ApiReceiptView",
		"ProgressView":      "ApiProgressView",
		"SubmitTaskRequest": "ApiSubmitTaskPayload",
	}

	extractTSInterface := func(name string) string {
		re := regexp.MustCompile(`(?s)export interface ` + regexp.QuoteMeta(name) + `[^{]*\{(.*?)\n\}`)
		m := re.FindStringSubmatch(tsText)
		if len(m) < 2 {
			t.Fatalf("missing TypeScript interface %s in clients/sdk/src/types.ts", name)
		}
		return m[1]
	}

	jsonTagRE := regexp.MustCompile(`json:"([^",]+)`)
	for _, decl := range goFile.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			tsName, mapped := goToTS[ts.Name.Name]
			if !mapped {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			tsBody := extractTSInterface(tsName)
			for _, field := range st.Fields.List {
				if field.Tag == nil {
					continue
				}
				m := jsonTagRE.FindStringSubmatch(field.Tag.Value)
				if len(m) < 2 || m[1] == "-" {
					continue
				}
				jsonKey := m[1]
				fieldRE := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(jsonKey) + `\??\s*:`)
				if !fieldRE.MatchString(tsBody) {
					t.Errorf("internal/api/types.go %s.%s (json:%q) missing from clients/sdk/src/types.ts interface %s", ts.Name.Name, field.Names[0].Name, jsonKey, tsName)
				}
			}
		}
	}

	// Ensure ApiTaskDetail.pending matches Go's string type (prevent regression back to boolean).
	detailBody := extractTSInterface("ApiTaskDetail")
	if !regexp.MustCompile(`(?m)^\s*pending\?\s*:\s*string;`).MatchString(detailBody) {
		t.Errorf("clients/sdk/src/types.ts ApiTaskDetail.pending must be typed as string to match internal/api/types.go")
	}
}

func maxControlDepth(node ast.Node, cur int) int {
	best := cur
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil || n == node {
			return true
		}
		switch stmt := n.(type) {
		case *ast.FuncLit:
			if d := maxControlDepth(stmt.Body, 0); d > best {
				best = d
			}
			return false
		case *ast.IfStmt:
			if cur+1 > best {
				best = cur + 1
			}
			if d := maxControlDepth(stmt.Body, cur+1); d > best {
				best = d
			}
			if stmt.Else != nil {
				if elseIf, ok := stmt.Else.(*ast.IfStmt); ok {
					if d := maxControlDepth(elseIf.Body, cur+1); d > best {
						best = d
					}
					if elseIf.Else != nil {
						if d := maxControlDepth(elseIf.Else, cur); d > best {
							best = d
						}
					}
				} else if d := maxControlDepth(stmt.Else, cur+1); d > best {
					best = d
				}
			}
			return false
		case *ast.ForStmt:
			if d := maxControlDepth(stmt.Body, cur+1); d > best {
				best = d
			}
			return false
		case *ast.RangeStmt:
			if d := maxControlDepth(stmt.Body, cur+1); d > best {
				best = d
			}
			return false
		case *ast.SwitchStmt:
			if d := maxControlDepth(stmt.Body, cur+1); d > best {
				best = d
			}
			return false
		case *ast.SelectStmt:
			if d := maxControlDepth(stmt.Body, cur+1); d > best {
				best = d
			}
			return false
		}
		return true
	})
	return best
}

func TestArchBranchNestingRatchet(t *testing.T) {
	root := repoRoot(t)
	const defaultMaxDepth = 4
	maxDepthByFunc := map[string]int{
		"internal/executor/agy/agy.go:ParseStreamLine":              5,
		"internal/executor/pi/pi.go:ParseStreamLine":                5,
		"internal/phone/phone.go:syncPass":                          5,
		"internal/plugin/plugin.go:ConfigFor":                       5,
		"internal/plugins/dreaming/validator.go:Validate":           5,
		"internal/runner/attachments.go:copyAttachmentsWithCleanup": 5,
		"internal/runner/lifecycle.go:setStatus":                    5,
		"internal/runner/stream.go:drain":                           7,
		"internal/workspace/projects.go:pruneArchiveLinks":          5,
		"internal/workspace/projects.go:syncProjectViews":           5,
		"internal/workspace/search.go:Search":                       5,
	}

	fset := token.NewFileSet()
	actualDepth := map[string]int{}
	for _, path := range walkNonTestGoFiles(t, root, "cmd", "internal") {
		rel := relPath(root, path)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			key := rel + ":" + fn.Name.Name
			d := maxControlDepth(fn.Body, 0)
			actualDepth[key] = d
			limit := defaultMaxDepth
			if override, ok := maxDepthByFunc[key]; ok {
				limit = override
			}
			if d > limit {
				t.Errorf("%s has control-flow nesting depth %d (limit %d); flatten with early returns or helper functions", key, d, limit)
			}
		}
	}
	for key, limit := range maxDepthByFunc {
		actual, ok := actualDepth[key]
		if !ok || actual <= defaultMaxDepth {
			t.Errorf("ratchet can be removed: %s now has nesting depth %d (<= %d); delete from maxDepthByFunc in internal/arch_test.go", key, actual, defaultMaxDepth)
		} else if actual < limit {
			t.Errorf("ratchet can be tightened: %s now has nesting depth %d (down from %d); update maxDepthByFunc in internal/arch_test.go", key, actual, limit)
		}
	}
}

func TestArchNoDuplicateClaudeMDAndRunbooksIsolated(t *testing.T) {
	root := repoRoot(t)
	claudePath := filepath.Join(root, "CLAUDE.md")
	if info, err := os.Lstat(claudePath); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("CLAUDE.md must be a symlink to AGENTS.md, not a duplicated regular file")
		} else if target, err := os.Readlink(claudePath); err != nil || target != "AGENTS.md" {
			t.Errorf("CLAUDE.md symlink target = %q (err=%v), want AGENTS.md", target, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "runbooks", "homebrew-tap.md")); err != nil {
		t.Errorf("human ops runbook runbooks/homebrew-tap.md must remain isolated under runbooks/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "homebrew-tap.md")); err == nil {
		t.Errorf("docs/homebrew-tap.md must be isolated under runbooks/, not duplicated in docs/")
	}
	info, err := os.Stat(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatalf("stat AGENTS.md: %v", err)
	}
	const maxAgentsBytes = 1500
	if info.Size() > maxAgentsBytes {
		t.Errorf("AGENTS.md size = %d B (limit %d B); enforce rules in arch_test.go instead of adding prose", info.Size(), maxAgentsBytes)
	}
	for _, retired := range []string{
		"docs/architecture.md",
		"docs/client-protocol.md",
		"docs/plugins.md",
		"clients/README.md",
		"assets/README.md",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(retired))); err == nil {
			t.Errorf("retired internal doc %s must not be re-added (pruned via blinded ablation)", retired)
		}
	}
}
