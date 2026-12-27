package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestMain is gh when the test's program is run by that name: a copy of it is
// the stand-in the tests put on PATH.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "gh" {
		os.Exit(standInGH(os.Getenv("GH_STANDIN"), os.Args[1:]))
	}
	os.Exit(m.Run())
}

// standInGH answers the calls add makes from the files of dir: releases.json,
// the bytes of each asset by its id, and logged-out and no-pr when gh is to
// fail there. It leaves the arguments of pr create in pr.json.
func standInGH(dir string, args []string) int {
	has := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
	fail := func(msg string) int { fmt.Fprintln(os.Stderr, msg); return 1 }
	give := func(name string) int {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return fail("gh: Not Found (HTTP 404)")
		}
		os.Stdout.Write(data)
		return 0
	}
	line := strings.Join(args, " ")
	switch {
	case strings.HasPrefix(line, "auth token"):
		if has("logged-out") {
			return fail("no oauth token found for github.com")
		}
		return 0
	case strings.Contains(line, "repos/"+driverRepo+"/releases?"):
		return give("releases.json")
	case strings.Contains(line, "repos/"+driverRepo+"/releases/assets/"):
		return give(line[strings.LastIndex(line, "/")+1:])
	case strings.HasPrefix(line, "pr create"):
		if has("no-pr") {
			return fail("GraphQL: was submitted too quickly")
		}
		data, _ := json.Marshal(args)
		os.WriteFile(filepath.Join(dir, "pr.json"), data, 0o644)
		fmt.Println("https://github.com/buildwarden/buildwarden-registry/pull/7")
		return 0
	}
	return fail("the stand-in for gh has no answer to: " + line)
}

const (
	driverRepo = "buildwarden/buildwarden-driver-test"
	addTag     = "v1.0.0-dev.1"
	addBranch  = "add/buildwarden-driver-test/" + addTag
	released   = "https://github.com/" + driverRepo + "/releases/download/" + addTag + "/"
)

// world is what add works with: a clone of a registry, its origin, a release
// behind the stand-in for gh, and a server of the release's files.
type world struct {
	t                  *testing.T
	clone, origin, gh  string
	files              map[string][]byte // what the server has, by URL
	release            release
	before, beforeRefs string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	w := &world{t: t, clone: filepath.Join(dir, "clone"), origin: filepath.Join(dir, "origin.git"),
		gh: filepath.Join(dir, "gh"), files: map[string][]byte{},
		release: release{TagName: addTag}}

	// autocrlf is a Windows clone's, which must not change an entry's bytes.
	config := filepath.Join(dir, "gitconfig")
	os.WriteFile(config, []byte("[user]\n\tname = t\n\temail = t@example.com\n[core]\n\tautocrlf = true\n\tsafecrlf = false\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	bin := filepath.Join(dir, "bin")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	program := "gh"
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	for _, d := range []string{bin, w.gh} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, program), data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_STANDIN", w.gh)

	// The entries' addresses are GitHub's: a server here answers for it.
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		data, ok := w.files["https://github.com"+r.URL.Path]
		if !ok {
			http.NotFound(rw, r)
			return
		}
		rw.Write(data)
	}))
	t.Cleanup(server.Close)
	real := http.DefaultTransport
	http.DefaultTransport = toServer{real, server.URL}
	t.Cleanup(func() { http.DefaultTransport = real })

	// The base has an entry already, and the attributes this repository has.
	w.git(dir, "init", "-q", "--bare", w.origin)
	w.git(dir, "clone", "-q", w.origin, w.clone)
	w.git(w.clone, "checkout", "-q", "-b", publishingBranch)
	attributes, err := os.ReadFile("../../.gitattributes")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(w.clone, ".gitattributes"), attributes, 0o644)
	put(t, w.clone, finch("0.1.0"), "")
	w.git(w.clone, "add", ".")
	w.git(w.clone, "commit", "-q", "-m", "base")
	w.git(w.clone, "push", "-q", "origin", publishingBranch)
	// The checkout has work of its own, on another branch.
	w.git(w.clone, "checkout", "-q", "-b", "work")
	os.WriteFile(filepath.Join(w.clone, "draft.txt"), []byte("mine"), 0o644)
	return w
}

type toServer struct {
	http.RoundTripper
	to string
}

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	u, err := url.Parse(s.to)
	if err != nil {
		return nil, err
	}
	r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
	return s.RoundTripper.RoundTrip(r)
}

func (w *world) git(dir string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// asset puts a file in the release.
func (w *world) asset(name string, data []byte) {
	w.t.Helper()
	id := int64(len(w.release.Assets) + 1)
	w.release.Assets = append(w.release.Assets, asset{ID: id, Name: name, URL: released + name})
	w.files[released+name] = data
	if err := os.WriteFile(filepath.Join(w.gh, fmt.Sprint(id)), data, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// driver puts a driver's file in the release, and returns its location.
func (w *world) driver(file string) string {
	w.t.Helper()
	data := []byte("the program " + file)
	w.asset(file, data)
	sum := sha256.Sum256(data)
	return released + file + "#sha256:" + hex.EncodeToString(sum[:])
}

// entry puts an entry in the release under the name its content gives.
func (w *world) entry(e Entry) {
	w.t.Helper()
	w.asset(assetName(e), entryBytes(w.t, e))
}

func assetName(e Entry) string {
	return "registry-entry-" + e.Name + "-" + strings.ReplaceAll(e.Host, "/", "-") + ".json"
}

// entryBytes is an entry in no form this tool writes, with a line ending git
// would convert, so that a test sees the bytes copied and not made again.
func entryBytes(t *testing.T, e Entry) []byte {
	t.Helper()
	data, err := json.MarshalIndent(e, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	return append(bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n")), "\r\n\r\n"...)
}

func testEntry(name, host, location string) Entry {
	return Entry{Name: name, Version: addTag[1:], SpecVersion: []int{1}, Host: host,
		Guests: []string{"vm:linux/arm64", "container:linux/arm64"}, Location: location}
}

// add runs add on the world's release, after noting how the clone and the
// origin are.
func (w *world) add(tag string) (string, []string) {
	w.t.Helper()
	draft := w.release
	draft.TagName, draft.Draft = "v0.9.0", true
	var list bytes.Buffer
	for _, r := range []release{draft, w.release} {
		if err := json.NewEncoder(&list).Encode(r); err != nil {
			w.t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(w.gh, "releases.json"), list.Bytes(), 0o644); err != nil {
		w.t.Fatal(err)
	}
	w.before, w.beforeRefs = w.checkout(), w.git(w.origin, "for-each-ref")
	var out strings.Builder
	problems := add(context.Background(), w.clone, publishingBranch, driverRepo, tag, &out)
	return out.String(), problems
}

// checkout is all of the clone that add must leave as it was.
func (w *world) checkout() string {
	return w.git(w.clone, "status", "--porcelain", "--branch", "--untracked-files=all") +
		w.git(w.clone, "for-each-ref", "refs/heads") + w.git(w.clone, "worktree", "list") +
		w.git(w.clone, "stash", "list")
}

// untouched fails unless add left the clone as it was, and, when nothing was
// to be pushed, the origin too.
func (w *world) untouched(pushed bool) {
	w.t.Helper()
	if after := w.checkout(); after != w.before {
		w.t.Errorf("the clone was\n%s\nand is\n%s", w.before, after)
	}
	if after := w.git(w.origin, "for-each-ref"); !pushed && after != w.beforeRefs {
		w.t.Errorf("the origin was\n%s\nand is\n%s", w.beforeRefs, after)
	}
}

func TestAdd(t *testing.T) {
	cases := map[string]struct {
		names, hosts []string
	}{
		"one name":                    {[]string{"qemu"}, []string{"darwin/arm64", "linux/amd64"}},
		"three names of the one file": {[]string{"docker", "finch", "podman"}, []string{"darwin/arm64"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.asset("third-party-licenses.txt", []byte("not an entry"))
			want := map[string][]byte{}
			for _, host := range c.hosts {
				location := w.driver("warden-driver-test-" + strings.ReplaceAll(host, "/", "-"))
				for _, n := range c.names {
					e := testEntry(n, host, location)
					w.entry(e)
					want[filepath.ToSlash(e.entryPath())] = entryBytes(t, e)
				}
			}
			out, problems := w.add(addTag)
			if len(problems) > 0 {
				t.Fatal(strings.Join(problems, "\n"))
			}
			w.untouched(true)

			// One commit on the base, of exactly the release's bytes.
			changed := strings.Fields(w.git(w.origin, "diff", "--name-status", publishingBranch, addBranch))
			if len(changed) != 2*len(want) {
				t.Errorf("the branch changes %v", changed)
			}
			if n := strings.TrimSpace(w.git(w.origin, "rev-list", "--count", publishingBranch+".."+addBranch)); n != "1" {
				t.Errorf("the branch has %s commits", n)
			}
			for path, data := range want {
				if got := w.git(w.origin, "show", addBranch+":"+path); got != string(data) {
					t.Errorf("%s is\n%q, the release has\n%q", path, got, data)
				}
				if !strings.Contains(out, path+"\n") {
					t.Errorf("%s is not in the output:\n%s", path, out)
				}
			}
			if !strings.HasSuffix(out, "\nopened https://github.com/buildwarden/buildwarden-registry/pull/7\n") {
				t.Errorf("the output is\n%s", out)
			}

			var pr []string
			data, _ := os.ReadFile(filepath.Join(w.gh, "pr.json"))
			if err := json.Unmarshal(data, &pr); err != nil {
				t.Fatal(err)
			}
			flag := func(name string) string { return pr[slices.Index(pr, name)+1] }
			if flag("--repo") != w.origin || flag("--base") != publishingBranch || flag("--head") != addBranch ||
				flag("--title") != "Add buildwarden-driver-test "+addTag {
				t.Errorf("gh %q", pr)
			}
			body := flag("--body")
			if !strings.Contains(body, "https://github.com/"+driverRepo+"/releases/tag/"+addTag) {
				t.Errorf("the text does not link the release:\n%s", body)
			}
			for _, n := range c.names {
				for _, host := range c.hosts {
					row := "| " + n + " | " + addTag[1:] + " | " + host + " | vm:linux/arm64, container:linux/arm64 |"
					if !strings.Contains(body, row) {
						t.Errorf("the text has not %q:\n%s", row, body)
					}
				}
			}
		})
	}
}

// TestAddRefuses: whatever stops add, no branch is on the origin, no worktree
// is left and the checkout is as it was.
func TestAddRefuses(t *testing.T) {
	good := func(w *world) Entry {
		return testEntry("qemu", "linux/amd64", w.driver("warden-driver-qemu-linux-amd64"))
	}
	cases := map[string]struct {
		tag   string // addTag when empty
		setup func(*world)
		want  []string
	}{
		"a tag with no v":         {tag: "1.0.0", want: []string{"1.0.0: want v and a version, such as v1.0.0-dev.1"}},
		"a tag of another module": {tag: "kit/v1.0.0", want: []string{"kit/v1.0.0: want v and a version, such as v1.0.0-dev.1"}},
		"no gh":                   {setup: onlyGit, want: []string{"gh is not on PATH"}},
		"gh logged out": {setup: func(w *world) { os.WriteFile(filepath.Join(w.gh, "logged-out"), nil, 0o644) },
			want: []string{"gh is not logged in: run gh auth login"}},
		"no release": {tag: "v3.0.0", want: []string{driverRepo + " has no release v3.0.0"}},
		"a draft": {setup: func(w *world) { w.entry(good(w)); w.release.Draft = true },
			want: []string{"the release " + addTag + " of " + driverRepo + " is still a draft: publish it first"}},
		"no entry": {setup: func(w *world) { w.driver("warden-driver-qemu-linux-amd64") },
			want: []string{"the release " + addTag + " of " + driverRepo + " has no registry entry"}},
		"not an entry": {setup: func(w *world) { w.asset("registry-entry-qemu-linux-amd64.json", []byte(`{"nom":"qemu"}`)) },
			want: []string{`registry-entry-qemu-linux-amd64.json: json: unknown field "nom"`}},
		// Each entry's faults are given, and one good entry is not enough.
		"two bad of three": {setup: func(w *world) {
			w.entry(good(w))
			a, b := good(w), good(w)
			a.Host, a.Guests = "linux/arm64", nil
			b.Host, b.Location = "darwin/arm64", "https://github.com/file"
			w.entry(a)
			w.entry(b)
		}, want: []string{
			"registry-entry-qemu-darwin-arm64.json: location: want the file's digest as its fragment, #sha256:<64 hex digits>",
			"registry-entry-qemu-linux-arm64.json: guests: want at least one",
		}},
		"another's name": {setup: func(w *world) { w.asset("registry-entry-qemu-linux-arm64.json", entryBytes(w.t, good(w))) },
			want: []string{"registry-entry-qemu-linux-arm64.json: it is the entry of qemu linux/amd64"}},
		"another version": {setup: func(w *world) { e := good(w); e.Version = "2.0.0"; w.entry(e) },
			want: []string{"registry-entry-qemu-linux-amd64.json: its version is 2.0.0, and the release is " + addTag}},
		"a location in no release": {setup: func(w *world) { e := good(w); e.Location = "https://github.com/file" + digest; w.entry(e) },
			want: []string{"registry-entry-qemu-linux-amd64.json: its location is not a file of this release: https://github.com/file" + digest}},
		"a location that leads out of the release": {setup: func(w *world) { e := good(w); e.Location = released + "../v9/file" + digest; w.entry(e) },
			want: []string{"registry-entry-qemu-linux-amd64.json: its location is not a file of this release: " + released + "../v9/file" + digest}},
		"already in the registry": {setup: func(w *world) {
			e := good(w)
			w.entry(e)
			w.git(w.clone, "checkout", "-q", publishingBranch)
			put(w.t, w.clone, e, "")
			w.git(w.clone, "add", "drivers")
			w.git(w.clone, "commit", "-q", "-m", "added before")
			w.git(w.clone, "push", "-q", "origin", publishingBranch)
			w.git(w.clone, "checkout", "-q", "work")
		}, want: []string{"drivers/qemu/1.0.0-dev.1/linux-amd64.json is already in the registry: an entry is immutable. Release a new version"}},
		"a file that is missing": {setup: func(w *world) {
			w.entry(good(w))
			delete(w.files, released+"warden-driver-qemu-linux-amd64")
		}, want: []string{"drivers/qemu/1.0.0-dev.1/linux-amd64.json: " + released + "warden-driver-qemu-linux-amd64: 404 Not Found"}},
		"a file with another digest": {setup: func(w *world) {
			w.entry(good(w))
			w.files[released+"warden-driver-qemu-linux-amd64"] = []byte("changed")
		}, want: []string{"drivers/qemu/1.0.0-dev.1/linux-amd64.json: " + released + "warden-driver-qemu-linux-amd64: sha256 is "}},
		"added before": {setup: func(w *world) {
			w.entry(good(w))
			w.git(w.clone, "push", "-q", "origin", publishingBranch+":refs/heads/"+addBranch)
		}, want: []string{"the branch " + addBranch + " is already on origin: open its pull request, or delete the branch to start again"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if c.setup != nil {
				c.setup(w)
			}
			tag := c.tag
			if tag == "" {
				tag = addTag
			}
			out, problems := w.add(tag)
			if len(problems) != len(c.want) {
				t.Fatalf("got\n%s\nwant\n%s", strings.Join(problems, "\n"), strings.Join(c.want, "\n"))
			}
			for i, p := range problems {
				if !strings.HasPrefix(p, c.want[i]) {
					t.Errorf("got\n%s\nwant\n%s", p, c.want[i])
				}
			}
			if out != "" {
				t.Errorf("it printed %q", out)
			}
			w.untouched(false)
		})
	}
}

// onlyGit makes git the one program on PATH.
func onlyGit(w *world) {
	w.t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		w.t.Fatal(err)
	}
	dir := w.t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, filepath.Base(git))); err != nil {
		w.t.Skip(err)
	}
	w.t.Setenv("PATH", dir)
}

// TestAddWithoutPullRequest: when gh fails at the last step, the branch is
// there, and the line that finishes the work is given.
func TestAddWithoutPullRequest(t *testing.T) {
	w := newWorld(t)
	w.entry(testEntry("qemu", "linux/amd64", w.driver("warden-driver-qemu-linux-amd64")))
	os.WriteFile(filepath.Join(w.gh, "no-pr"), nil, 0o644)
	_, problems := w.add(addTag)
	if len(problems) != 1 {
		t.Fatalf("problems: %q", problems)
	}
	for _, want := range []string{"was submitted too quickly", "\ngh pr create --repo ",
		" --head " + addBranch + " --title 'Add buildwarden-driver-test " + addTag + "' --body '"} {
		if !strings.Contains(problems[0], want) {
			t.Errorf("%q is not in\n%s", want, problems[0])
		}
	}
	w.untouched(true)
	w.git(w.origin, "rev-parse", "--verify", "refs/heads/"+addBranch)
}

// TestAddInterrupted: an interrupt cancels add's context, and what add made
// is removed all the same.
func TestAddInterrupted(t *testing.T) {
	w := newWorld(t)
	e := testEntry("qemu", "linux/amd64", w.driver("warden-driver-qemu-linux-amd64"))
	w.entry(e)
	ctx, cancel := context.WithCancel(context.Background())
	real := http.DefaultTransport
	defer func() { http.DefaultTransport = real }()
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		return nil, r.Context().Err()
	})
	w.add("v3.0.0") // writes the release's list and notes the clone
	if problems := add(ctx, w.clone, publishingBranch, driverRepo, addTag, io.Discard); len(problems) == 0 {
		t.Error("an interrupted add succeeded")
	}
	w.untouched(false)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
