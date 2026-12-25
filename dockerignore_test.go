package gemcp_test

import (
	"os"
	"testing"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

// BuildKit reads .dockerignore with these same two packages, so this checks the
// rules as `docker compose up --build` applies them to the `COPY . .` context.
func TestDockerignoreExcludesEnvFilesAtAnyDepth(t *testing.T) {
	file, err := os.Open(".dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	patterns, err := ignorefile.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := patternmatcher.New(patterns)
	if err != nil {
		t.Fatal(err)
	}

	for path, wantExcluded := range map[string]bool{
		".env":                   true,
		".env.local":             true,
		"deploy/.env":            true,
		"deploy/.env.production": true,
		"frontend/.env.local":    true,
		"foo/bar/.env.prod":      true,

		// Templates with placeholder values, and source files with similar names.
		".env.example":              false,
		"deploy/env.local.example":  false,
		"ent/environment.go":        false,
		"internal/config/dotenv.go": false,
	} {
		excluded, err := matcher.MatchesOrParentMatches(path)
		if err != nil {
			t.Fatalf("match %s: %v", path, err)
		}
		if excluded != wantExcluded {
			t.Errorf("%s excluded from the Docker build context = %t, want %t", path, excluded, wantExcluded)
		}
	}
}
