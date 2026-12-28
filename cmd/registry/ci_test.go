package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestOnlyEntriesChanged: CI skips the go job for a pull request that changes
// files under drivers/ alone, and for no other. Skipped wrongly, a change to
// the tool would merge untested and green.
func TestOnlyEntriesChanged(t *testing.T) {
	const skipped, runs = "entries_only=true\n", ""
	for _, c := range []struct {
		name, base string
		add, gone  []string
		want       string
	}{
		{"entries", "main", []string{"drivers/new"}, []string{"drivers/old"}, skipped},
		{"an entry and the tool", "main", []string{"drivers/new", "tool"}, nil, runs},
		{"the tool", "main", []string{"tool"}, nil, runs},
		{"a file outside deleted", "main", nil, []string{"readme"}, runs},
		{"an entry moved out", "main", []string{"old"}, []string{"drivers/old"}, runs},
		{"a file moved in", "main", []string{"drivers/readme"}, []string{"readme"}, runs},
		{"a path that only starts as drivers", "main", []string{"drivers2/new"}, nil, runs},
		{"no base to compare with", "missing", []string{"drivers/new"}, nil, runs},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			git := func(args ...string) {
				t.Helper()
				out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			// A file's content is its base name, so that a moved one is a rename to git.
			commit := func(files ...string) {
				t.Helper()
				for _, file := range files {
					path := filepath.Join(dir, file)
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(filepath.Base(file)+"\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				git("add", "-A")
				git("commit", "-q", "-m", "c")
			}
			git("init", "-q", "-b", "main")
			commit("drivers/old", "readme")
			git("checkout", "-q", "-b", "change")
			for _, file := range c.gone {
				git("rm", "-q", file)
			}
			commit(c.add...)
			// GitHub checks out the pull request merged into its base, which
			// may gain changes of its own that are not the pull request's.
			git("checkout", "-q", "main")
			commit("tool2")
			git("checkout", "-q", "-b", "merged")
			git("merge", "-q", "--no-ff", "-m", "m", "change")
			git("checkout", "-q", "main")
			commit("tool3")
			git("checkout", "-q", "merged")

			output := filepath.Join(dir, "output")
			out, err := step(t, "../../.github/workflows/ci.yml", "only entries changed", dir,
				"BASE="+c.base, "GITHUB_OUTPUT="+output)
			got, _ := os.ReadFile(output)
			if err != nil || string(got) != c.want {
				t.Errorf("err %v, output %q\n%s", err, got, out)
			}
		})
	}
}
