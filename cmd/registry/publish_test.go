package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

const publishWorkflow = "../../.github/workflows/publish.yml"

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// one is what pattern's group matches in text, which has it once.
func one(t *testing.T, text, pattern string) string {
	t.Helper()
	m := regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1)
	if len(m) != 1 {
		t.Fatalf("%s matches %d times", pattern, len(m))
	}
	return m[0][1]
}

// TestOneBranchPublishes: the branch that is published is the one a release is
// added to, and the workflow runs on nothing else.
func TestOneBranchPublishes(t *testing.T) {
	on := one(t, readFile(t, publishWorkflow), `(?ms)^on:\n(.*?)\n\n`)
	if want := "  push:\n    branches: [" + publishingBranch + "]"; on != want {
		t.Errorf("the workflow runs on\n%s\nwant\n%s", on, want)
	}
}

// TestNoRunIsCancelled: the newest commit's run publishes whatever else runs or
// waits. Without queue: max an old run that is run again cancels it while it
// waits, and with cancel-in-progress a deployment stops part way.
func TestNoRunIsCancelled(t *testing.T) {
	got := one(t, readFile(t, publishWorkflow), `(?ms)^concurrency:\n(.*?)\n\n`)
	if want := "  group: publish\n  queue: max\n  cancel-in-progress: false"; got != want {
		t.Errorf("the workflow's concurrency is\n%s\nwant\n%s", got, want)
	}
}

// TestOneAddress: the files awaited, the suite's run and the README are of
// one address.
func TestOneAddress(t *testing.T) {
	address := one(t, readFile(t, publishWorkflow), `(?m)^ +BASE: (\S+)$`)
	target := one(t, readFile(t, "../../conformance/targets/published.toml"), `(?m)^base = "(.*)"$`)
	if target != address {
		t.Errorf("the workflow awaits %s, and the suite runs on %s", address, target)
	}
	if !strings.Contains(readFile(t, "../../README.md"), address) {
		t.Errorf("the README does not give %s", address)
	}
}

// step runs the script of a workflow's step of a name, as GitHub runs one of
// `shell: bash`. The deploy job runs no file of the repository, so its script is
// in the workflow, and tested there.
func step(t *testing.T, workflow, name, dir string, env ...string) (string, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the workflow's steps run on Linux")
	}
	_, rest, ok := strings.Cut(readFile(t, workflow), "- name: "+name+"\n")
	if !ok {
		t.Fatalf("no step %q", name)
	}
	_, rest, _ = strings.Cut(rest, "        run: |\n")
	var script strings.Builder
	for _, line := range strings.Split(rest, "\n") {
		line, in := strings.CutPrefix(line, "          ")
		if !in {
			break
		}
		script.WriteString(line + "\n")
	}
	if script.Len() == 0 {
		t.Fatalf("the step %q has no script", name)
	}
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script.String())
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestOnlyTheNewestCommitIsDeployed: an old run that is run again stops, and
// is green.
func TestOnlyTheNewestCommitIsDeployed(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "owner", "registry")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", publishingBranch)
	git("commit", "-q", "--allow-empty", "-m", "old")
	old := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "new")

	for _, c := range []struct {
		name, sha, ref, want string
		fails                bool
	}{
		{"the newest", git("rev-parse", "HEAD"), publishingBranch, "newest=true\n", false},
		{"an old one", old, publishingBranch, "newest=false\n", false},
		{"a branch that is gone", old, "gone", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "output")
			out, err := step(t, publishWorkflow, "this commit is the branch's newest", dir,
				"GITHUB_SERVER_URL="+dir, "GITHUB_REPOSITORY=owner/registry",
				"GITHUB_REF=refs/heads/"+c.ref, "GITHUB_SHA="+c.sha, "GITHUB_OUTPUT="+output)
			got, _ := os.ReadFile(output)
			if (err != nil) != c.fails || string(got) != c.want {
				t.Errorf("err %v, output %q\n%s", err, got, out)
			}
		})
	}
}

// TestServedWaits: the address is read until it gives the new files, and the
// run fails when it does not in time.
func TestServedWaits(t *testing.T) {
	dir := t.TempDir()
	if err := compile(map[string][]Entry{"finch": {finch("0.2.0")}}, filepath.Join(dir, "dist")); err != nil {
		t.Fatal(err)
	}
	files := http.FileServer(http.Dir(filepath.Join(dir, "dist")))
	for _, c := range []struct {
		name  string
		late  int32 // how many answers are of the site as it was
		wait  string
		fails bool
	}{
		{"at once", 0, "0", false},
		{"after old copies", 3, "60", false},
		{"never", 1 << 30, "1", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var answers atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch n := answers.Add(1); {
				case n > c.late:
					files.ServeHTTP(w, r)
				case n == 1:
					http.NotFound(w, r)
				default:
					w.Write([]byte("{}\n"))
				}
			}))
			defer server.Close()
			out, err := step(t, publishWorkflow, "the address serves the compiled files", dir,
				"BASE="+server.URL+"/", "WAIT_SECONDS="+c.wait, "EVERY_SECONDS=0.1")
			if (err != nil) != c.fails {
				t.Errorf("err %v\n%s", err, out)
			}
			for _, file := range []string{"drivers.json", "drivers/finch.json"} {
				if !c.fails && !strings.Contains(out, file+" is served\n") {
					t.Errorf("%s was not read:\n%s", file, out)
				}
			}
		})
	}
}

// TestCompiledFilesConform runs the driver-registry suite, as make conformance
// does, on what this registry has not yet: no entry, and several drivers.
func TestCompiledFilesConform(t *testing.T) {
	reason := "boots no guest"
	yanked := finch("0.1.0")
	yanked.Yanked = &reason
	linux := finch("0.2.0")
	linux.Host = "linux/amd64"
	qemu := Entry{Name: "qemu", Version: "1.0.0-dev.1", SpecVersion: []int{1}, Host: "linux/amd64",
		Guests: []string{"vm:linux/amd64"}, Relay: &Relay{Forms: []string{"linux-vm"}, SpecVersion: []int{1}},
		Location: "https://example.com/warden-driver-qemu-linux-amd64" + digest}
	for name, entries := range map[string][]Entry{
		"no entries":      nil,
		"several drivers": {yanked, finch("0.2.0"), linux, qemu},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, e := range entries {
				put(t, root, e, "")
			}
			byName, problems := load(root)
			if len(problems) > 0 {
				t.Fatal(problems)
			}
			if err := compile(byName, filepath.Join(root, "dist")); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "target.toml")
			if err := os.WriteFile(target, []byte("role = \"registry\"\n[registry]\nbase = \"dist\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("go", "-C", "../../conformance/driver-registry", "tool",
				"bw-conformance-driver-registry", "run", "-target", target)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}
