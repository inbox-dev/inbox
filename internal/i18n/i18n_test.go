package i18n

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var formatVerbRE = regexp.MustCompile(`%(?:%|(?:\[\d+\])?[-+# 0]*(?:\*(?:\[\d+\])?|\d+)?(?:\.(?:\*(?:\[\d+\])?|\d+))?[vTtbcdoOqxXUeEfFgGsp])`)

func extractFormatVerbs(s string) []string {
	matches := formatVerbRE.FindAllString(s, -1)
	verbs := make([]string, 0, len(matches))
	for _, m := range matches {
		if m == "%%" {
			continue
		}
		verbs = append(verbs, m[len(m)-1:])
	}
	return verbs
}

func checkNoDuplicateJSONKeys(t *testing.T, locale string, raw []byte) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		t.Fatalf("%s: decode start: %v", locale, err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		t.Fatalf("%s: expected JSON object, got %v", locale, tok)
	}
	seen := map[string]bool{}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			t.Fatalf("%s: decode key: %v", locale, err)
		}
		key, ok := kTok.(string)
		if !ok {
			t.Fatalf("%s: expected string key, got %T", locale, kTok)
		}
		if seen[key] {
			t.Errorf("%s: duplicate key %q in messages.json", locale, key)
		}
		seen[key] = true
		var val string
		if err := dec.Decode(&val); err != nil {
			t.Fatalf("%s: decode value for %q: %v", locale, key, err)
		}
	}
}

func TestCatalogKeyParityAndNonEmpty(t *testing.T) {
	supported := Supported()
	if len(supported) < 2 || supported[0] != DefaultLocale {
		t.Fatalf("unexpected supported locales: %v", supported)
	}
	base := catalogs[DefaultLocale]
	if len(base) == 0 {
		t.Fatal("default catalog is empty")
	}

	for _, loc := range supported {
		raw, err := localeFS.ReadFile(path.Join("locales", loc, "messages.json"))
		if err != nil {
			t.Fatalf("read %s messages.json: %v", loc, err)
		}
		checkNoDuplicateJSONKeys(t, loc, raw)

		cat := catalogs[loc]
		for key, baseVal := range base {
			if strings.TrimSpace(baseVal) == "" {
				t.Errorf("%s: empty value for key %q", DefaultLocale, key)
			}
			if loc == DefaultLocale {
				continue
			}
			val, ok := cat[key]
			if !ok {
				t.Errorf("locale %q is missing key %q", loc, key)
				continue
			}
			if strings.TrimSpace(val) == "" {
				t.Errorf("locale %q has empty value for key %q", loc, key)
			}
		}
		if loc != DefaultLocale {
			for key := range cat {
				if _, ok := base[key]; !ok {
					t.Errorf("locale %q has extra key %q not present in %q", loc, key, DefaultLocale)
				}
			}
		}
	}
}

func TestCatalogFormatVerbParity(t *testing.T) {
	base := catalogs[DefaultLocale]
	for _, loc := range Supported() {
		if loc == DefaultLocale {
			continue
		}
		cat := catalogs[loc]
		for key, baseVal := range base {
			val, ok := cat[key]
			if !ok {
				continue
			}
			want := extractFormatVerbs(baseVal)
			got := extractFormatVerbs(val)
			wantSorted := append([]string(nil), want...)
			gotSorted := append([]string(nil), got...)
			sort.Strings(wantSorted)
			sort.Strings(gotSorted)
			if !reflect.DeepEqual(wantSorted, gotSorted) {
				t.Errorf("locale %q key %q format verbs %v do not match %s verbs %v", loc, key, got, DefaultLocale, want)
			}
		}
	}
}

func TestTemplateFileParityAndRender(t *testing.T) {
	want := TemplateNames()
	if len(want) == 0 {
		t.Fatal("expected bundled locale templates")
	}
	for _, loc := range Supported() {
		entries, err := fs.ReadDir(localeFS, path.Join("locales", loc))
		if err != nil {
			t.Fatalf("read locale %q dir: %v", loc, err)
		}
		var got []string
		for _, entry := range entries {
			if entry.IsDir() || entry.Name() == "messages.json" {
				continue
			}
			got = append(got, entry.Name())
			raw, err := RawTemplate(loc, entry.Name())
			if err != nil {
				t.Errorf("RawTemplate(%q, %q): %v", loc, entry.Name(), err)
			}
			if strings.TrimSpace(string(raw)) == "" {
				t.Errorf("locale %q template %q is empty", loc, entry.Name())
			}
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("locale %q templates %v do not match %s templates %v", loc, got, DefaultLocale, want)
		}

		rendered, err := RenderTemplate(loc, "welcome.md", struct {
			DefaultProject string
		}{DefaultProject: "demo"})
		if err != nil {
			t.Errorf("RenderTemplate(%q, welcome.md): %v", loc, err)
		}
		if !strings.Contains(rendered, "projects/demo/") {
			t.Errorf("RenderTemplate(%q, welcome.md) missing rendered project: %q", loc, rendered)
		}
	}
}

func TestLocaleNormalizationAndFallbacks(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "en"},
		{"en", "en"},
		{"EN", "en"},
		{"en-US", "en"},
		{"en_GB", "en"},
		{"zh", "zh"},
		{"ZH", "zh"},
		{"zh-CN", "zh"},
		{"zh_Hans", "zh"},
		{"fr", "en"},
		{"ja-JP", "en"},
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if !IsSupported("en") || !IsSupported("zh") {
		t.Fatal("expected en and zh to be supported")
	}
	if IsSupported("") || IsSupported("zh-CN") || IsSupported("fr") {
		t.Fatal("unexpected IsSupported match")
	}
	if got := T("en", "missing.key"); got != "missing.key" {
		t.Fatalf("missing key fallback = %q, want missing.key", got)
	}
	if got := T("fr", "cli.banner.tagline"); got != T("en", "cli.banner.tagline") {
		t.Fatalf("unknown locale did not fall back to en: %q", got)
	}
	if _, err := RawTemplate("fr", "contract.md"); err == nil {
		t.Fatal("RawTemplate accepted unsupported locale")
	}
	if got := Template("fr", "help.txt"); got != Template("en", "help.txt") {
		t.Fatal("Template did not fall back to en for unknown locale")
	}
	replies := AllValues("receipt.heading.reply")
	if !reflect.DeepEqual(replies, []string{"Your reply", "你的答复"}) {
		t.Fatalf("AllValues(receipt.heading.reply) = %v", replies)
	}
}

func TestCodebaseCallSitesAndCatalogUsage(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err != nil {
		t.Skip("repo root unavailable")
	}
	base := catalogs[DefaultLocale]
	tplSet := map[string]bool{}
	for _, name := range TemplateNames() {
		tplSet[name] = true
	}

	usedKeys := map[string]bool{}
	fset := token.NewFileSet()
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				t.Errorf("parse %s: %v", p, err)
				return nil
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok || pkg.Name != "i18n" {
					return true
				}
				pos := fset.Position(call.Pos())
				unquote := func(arg ast.Expr) (string, bool) {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return "", false
					}
					v, err := strconv.Unquote(lit.Value)
					return v, err == nil
				}
				switch sel.Sel.Name {
				case "T":
					if len(call.Args) == 2 {
						if key, ok := unquote(call.Args[1]); ok {
							usedKeys[key] = true
							if _, exists := base[key]; !exists {
								t.Errorf("%s: unknown i18n key %q", pos, key)
							}
						}
					}
				case "Tf":
					if len(call.Args) >= 2 {
						if key, ok := unquote(call.Args[1]); ok {
							usedKeys[key] = true
							val, exists := base[key]
							if !exists {
								t.Errorf("%s: unknown i18n key %q", pos, key)
							} else {
								wantArgs := len(extractFormatVerbs(val))
								gotArgs := len(call.Args) - 2
								if gotArgs != wantArgs {
									t.Errorf("%s: i18n.Tf(%q) passed %d arg(s), template expects %d", pos, key, gotArgs, wantArgs)
								}
							}
						}
					}
				case "AllValues":
					if len(call.Args) == 1 {
						if key, ok := unquote(call.Args[0]); ok {
							usedKeys[key] = true
							if _, exists := base[key]; !exists {
								t.Errorf("%s: unknown i18n key %q", pos, key)
							}
						}
					}
				case "Template", "RawTemplate", "RenderTemplate":
					if len(call.Args) >= 2 {
						if name, ok := unquote(call.Args[1]); ok && !tplSet[name] {
							t.Errorf("%s: unknown i18n template %q", pos, name)
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}

	for key := range base {
		if !usedKeys[key] {
			t.Errorf("unused i18n catalog key %q (remove or reference it)", key)
		}
	}
}
