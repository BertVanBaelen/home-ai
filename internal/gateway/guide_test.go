package gateway

// This test keeps docs/adding-a-client.md true: a file the guide names must exist,
// so a move or a rename in the repository fails here instead of misleading the AI
// that follows the guide. Only inline code (`like this`, outside code fences) is
// read, and only a token that starts like a path of this repository counts.

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	repoRoot  = "../../"
	guideFile = repoRoot + "docs/adding-a-client.md"
)

var inlineCode = regexp.MustCompile("`([^`]+)`")

// repoPathStarts are the places of this repository the guide may name. The guide
// also names files of the Saldo repository (server/...): those are not checked here.
var repoPathStarts = []string{"internal/", "docs/", "home-ai/", "contract/", "cmd/", ".github/"}

// guidePaths returns the inline-code tokens of the guide that are paths of this
// repository. A trailing "/" in a token means a directory.
func guidePaths(guide string) []string {
	var paths []string
	fenced := false
	for _, line := range strings.Split(guide, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		for _, m := range inlineCode.FindAllStringSubmatch(line, -1) {
			tok := m[1]
			isPath := tok == "README.md" || tok == "go.mod"
			for _, start := range repoPathStarts {
				isPath = isPath || strings.HasPrefix(tok, start)
			}
			if isPath && !strings.ContainsAny(tok, " <>*{}|") && !strings.Contains(tok, "...") {
				paths = append(paths, tok)
			}
		}
	}
	return paths
}

func TestAddingAClientGuide(t *testing.T) {
	raw, err := os.ReadFile(guideFile)
	if err != nil {
		t.Fatal(err)
	}
	guide := string(raw)

	t.Run("names real files", func(t *testing.T) {
		paths := guidePaths(guide)
		if len(paths) == 0 {
			t.Fatal("the guide names no file of this repository in backticks")
		}
		var missing []string
		for _, p := range paths {
			info, err := os.Stat(repoRoot + strings.TrimSuffix(p, "/"))
			if err != nil || (strings.HasSuffix(p, "/") && !info.IsDir()) {
				missing = append(missing, p)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			t.Errorf("the guide names files that do not exist: %v", slices.Compact(missing))
		}
	})

	t.Run("names the worked example", func(t *testing.T) {
		if _, ok := LookupProfile("saldo-categorise"); !ok {
			t.Fatal("the gateway has no profile saldo-categorise")
		}
		if !strings.Contains(guide, "saldo-categorise") {
			t.Error("the guide never names the worked example, the profile saldo-categorise")
		}
	})
}
