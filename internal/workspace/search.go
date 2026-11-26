package workspace

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type SearchMatch struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Excerpt string `json:"excerpt"`
	Path    string `json:"path"`
	Score   int    `json:"score"`
	updated string
}

// Search includes archived tasks. It only reads task documents, never raw model
// streams, arbitrary attachments or unsubmitted receipt drafts. Keywords are
// case-insensitive AND terms; no semantic equivalence or automatic merge is implied.
func Search(p Paths, query, project string) ([]SearchMatch, error) {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil, fmt.Errorf("search requires keywords")
	}
	if len(terms) > 8 || len([]rune(query)) > 256 {
		return nil, fmt.Errorf("search accepts up to 8 keywords and 256 characters")
	}
	tasks, err := List(p)
	if err != nil {
		return nil, err
	}
	matches := []SearchMatch{}
	for _, task := range tasks {
		if project != "" && NormalizeProject(task.Meta.Project) != project && task.Meta.Project != project {
			continue
		}
		documents := []string{}
		title := task.ID
		names := []string{"request.md", "receipt.md", "replies.md", ".run/prev-receipt.md"}
		// Most recent twenty receipts keep lookups bounded without hiding the last
		// accepted/rejected outcome behind a newly published receipt.
		roundsDir := filepath.Join(task.Path, ".run", "rounds")
		if regularSearchDir(filepath.Join(task.Path, ".run")) && regularSearchDir(roundsDir) {
			entries, readErr := os.ReadDir(roundsDir)
			if readErr != nil {
				slog.Warn("history rounds unavailable", "task", task.ID)
			}
			rounds := []string{}
			for _, entry := range entries {
				if !entry.IsDir() && searchRound.MatchString(entry.Name()) {
					rounds = append(rounds, entry.Name())
				}
			}
			sort.Slice(rounds, func(i, j int) bool {
				a, _ := strconv.Atoi(strings.TrimSuffix(rounds[i], "-receipt.md"))
				b, _ := strconv.Atoi(strings.TrimSuffix(rounds[j], "-receipt.md"))
				return a > b
			})
			if len(rounds) > 20 {
				rounds = rounds[:20]
			}
			for _, name := range rounds {
				names = append(names, ".run/rounds/"+name)
			}
		}
		for _, name := range names {
			if name == ".run/prev-receipt.md" && task.Status != "running" {
				continue
			}
			raw, err := searchDocument(filepath.Join(task.Path, filepath.FromSlash(name)))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				slog.Warn("history document skipped", "task", task.ID, "document", name)
				continue
			}
			_, body := ReadDocument(raw)
			if strings.HasSuffix(name, "receipt.md") {
				body, _ = SplitAnswer(body)
				body = searchSession.ReplaceAllString(body, "")
			}
			body = searchComments.ReplaceAllString(body, "")
			if name == "request.md" {
				for _, line := range strings.Split(body, "\n") {
					if clean := searchPlain(strings.TrimLeft(strings.TrimSpace(line), "# ")); clean != "" {
						title = searchClip(clean, 90)
						break
					}
				}
			}
			documents = append(documents, body)
		}
		all := strings.ToLower(task.ID + "\n" + task.Meta.Title + "\n" + strings.Join(documents, "\n"))
		score := 0
		matched := true
		for _, term := range terms {
			if !strings.Contains(all, term) {
				matched = false
				break
			}
			score++
			if strings.Contains(strings.ToLower(task.ID+" "+title), term) {
				score += 3
			}
		}
		if !matched {
			continue
		}
		excerpt := ""
		for _, doc := range documents {
			for _, line := range strings.Split(doc, "\n") {
				for _, term := range terms {
					if strings.Contains(strings.ToLower(line), term) {
						excerpt = searchExcerpt(searchPlain(line), term)
						break
					}
				}
				if excerpt != "" {
					break
				}
			}
			if excerpt != "" {
				break
			}
		}
		matches = append(matches, SearchMatch{ID: task.ID, Status: task.Status, Project: task.Meta.Project, Title: title, Excerpt: excerpt, Path: task.Path, Score: score, updated: task.Meta.Updated})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		if cmp := CompareTimestamps(matches[i].updated, matches[j].updated); cmp != 0 {
			return cmp > 0
		}
		return matches[i].ID < matches[j].ID
	})
	if len(matches) > 50 {
		matches = matches[:50]
	}
	return matches, nil
}

var searchComments = regexp.MustCompile(`(?s)<!--.*?-->`)
var searchRound = regexp.MustCompile(`^[0-9]+-receipt\.md$`)
var searchSession = regexp.MustCompile(`(?s)<!-- inbox-session:start -->.*?<!-- inbox-session:end -->`)
var searchANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func searchPlain(s string) string {
	s = searchANSI.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
func searchClip(s string, limit int) string {
	runes := []rune(s)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}
func searchExcerpt(line, term string) string {
	pos := strings.Index(strings.ToLower(line), term)
	if pos > 0 {
		before := []rune(line[:pos])
		if len(before) > 45 {
			line = "…" + string(before[len(before)-45:]) + line[pos:]
		}
	}
	return searchClip(line, 220)
}
func searchDocument(path string) (string, error) {
	// .run must not redirect a history search outside the selected task.
	if filepath.Base(filepath.Dir(path)) == ".run" {
		info, err := os.Lstat(filepath.Dir(path))
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("history directory is not a regular directory")
		}
	}
	if filepath.Base(filepath.Dir(path)) == "rounds" && (!regularSearchDir(filepath.Dir(path)) || !regularSearchDir(filepath.Dir(filepath.Dir(path)))) {
		return "", fmt.Errorf("history directory is not a regular directory")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("history document is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 2<<20))
	return string(raw), err
}

func regularSearchDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
