package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// publishingBranch is the branch whose entries are published, and so the one
// a release is added to. .github/workflows/publish.yml names it too, and
// TestOneBranchPublishes holds the two equal.
const publishingBranch = "program/componentization"

// repositoryRE is a GitHub repository, <owner>/<repository>.
var repositoryRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

// release is a GitHub release, as its API gives it.
type release struct {
	TagName string  `json:"tag_name"`
	Draft   bool    `json:"draft"`
	Assets  []asset `json:"assets"`
}

type asset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// newEntry is an entry of a release: the bytes the registry keeps, and what
// they say.
type newEntry struct {
	Entry
	data []byte
	path string // its place in the registry, with slashes
}

// add copies the entries of a driver's release onto a branch of their own and
// opens its pull request, or returns every reason it did not. It works in a
// temporary worktree, so the checkout at root is not touched.
func add(ctx context.Context, root, base, repository, tag string, out io.Writer) (problems []string) {
	stop := func(err error) []string { return append(problems, err.Error()) }

	version, ok := strings.CutPrefix(tag, "v")
	if _, err := parseVersion(version); !ok || err != nil {
		return stop(fmt.Errorf("%s: want v and a version, such as v1.0.0-dev.1", tag))
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return stop(errors.New("gh is not on PATH"))
	}
	if _, err := run(ctx, root, "gh", "auth", "token", "--hostname", "github.com"); err != nil {
		return stop(errors.New("gh is not logged in: run gh auth login"))
	}

	tmp, err := os.MkdirTemp("", "registry-add-")
	if err != nil {
		return stop(err)
	}
	defer os.RemoveAll(tmp)
	remoteBase := "origin/" + base
	if _, err := run(ctx, root, "git", "fetch", "--quiet", "origin",
		"+refs/heads/"+base+":refs/remotes/"+remoteBase); err != nil {
		return stop(err)
	}
	// Detached, so that there is no local branch to clean up, nor one of the
	// user's to run into.
	tree := filepath.Join(tmp, "worktree")
	defer func() {
		// An interrupted run cleans up as well, so not by its context.
		if _, err := os.Stat(tree); err != nil {
			return
		}
		if _, err := run(context.WithoutCancel(ctx), root, "git", "worktree", "remove", "--force", tree); err != nil {
			problems = append(problems, err.Error())
		}
	}()
	if _, err := run(ctx, root, "git", "worktree", "add", "--quiet", "--detach", tree,
		"refs/remotes/"+remoteBase); err != nil {
		return stop(err)
	}

	_, name, _ := strings.Cut(repository, "/")
	branch := "add/" + name + "/" + tag
	there, err := run(ctx, root, "git", "ls-remote", "origin", "refs/heads/"+branch)
	if err != nil {
		return stop(err)
	}
	if there != "" {
		return stop(fmt.Errorf("the branch %s is already on origin: open its pull request, "+
			"or delete the branch to start again", branch))
	}

	rel, err := findRelease(ctx, root, repository, tag)
	if err != nil {
		return stop(err)
	}
	entries, problems := releaseEntries(ctx, root, repository, rel)
	for _, e := range entries {
		if _, err := os.Lstat(filepath.Join(tree, e.path)); err == nil {
			problems = append(problems, e.path+
				" is already in the registry: an entry is immutable. Release a new version")
		}
	}
	if len(problems) > 0 {
		return problems
	}
	for _, e := range entries {
		file := filepath.Join(tree, e.path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return stop(err)
		}
		if err := os.WriteFile(file, e.data, 0o644); err != nil {
			return stop(err)
		}
	}
	if problems := checkAdded(ctx, tree, remoteBase, filepath.Join(tmp, "dist"), entries); len(problems) > 0 {
		return problems
	}

	title := "Add " + name + " " + tag
	for _, args := range [][]string{
		{"add", "--", "drivers"},
		{"commit", "--quiet", "-m", title},
		{"push", "--quiet", "origin", "HEAD:refs/heads/" + branch},
	} {
		if _, err := run(ctx, tree, "git", args...); err != nil {
			return stop(err)
		}
	}
	for _, e := range entries {
		fmt.Fprintln(out, e.path)
	}

	origin, err := run(ctx, root, "git", "remote", "get-url", "origin")
	if err != nil {
		return stop(err)
	}
	pr := []string{"pr", "create", "--repo", origin, "--base", base, "--head", branch,
		"--title", title, "--body", description(repository, tag, entries)}
	url, err := run(ctx, root, "gh", pr...)
	if err != nil {
		return stop(fmt.Errorf("%w\nThe branch %s is pushed, and only its pull request is missing. This opens it:\n%s",
			err, branch, shellLine("gh", pr)))
	}
	fmt.Fprintln(out, "opened", url)
	return nil
}

// findRelease is the published release of a tag. It lists the releases, since
// asked for one tag GitHub does not tell a draft from none.
func findRelease(ctx context.Context, dir, repository, tag string) (release, error) {
	list, err := run(ctx, dir, "gh", "api", "--hostname", "github.com", "--paginate",
		"repos/"+repository+"/releases?per_page=100", "--jq", ".[]")
	if err != nil {
		return release{}, err
	}
	draft := false
	for dec := json.NewDecoder(strings.NewReader(list)); ; {
		var r release
		if err := dec.Decode(&r); err == io.EOF {
			break
		} else if err != nil {
			return release{}, fmt.Errorf("the releases of %s: %w", repository, err)
		}
		if r.TagName == tag && !r.Draft {
			return r, nil
		}
		draft = draft || r.TagName == tag
	}
	if draft {
		return release{}, fmt.Errorf("the release %s of %s is still a draft: publish it first", tag, repository)
	}
	return release{}, fmt.Errorf("%s has no release %s", repository, tag)
}

// releaseEntries downloads the entries of a release and returns them with
// everything wrong with them. A release's other files are not looked at.
func releaseEntries(ctx context.Context, dir, repository string, rel release) ([]newEntry, []string) {
	var entries []newEntry
	var problems []string
	files := map[string]bool{}
	for _, a := range rel.Assets {
		files[a.URL] = true
	}
	found := false
	slices.SortFunc(rel.Assets, func(a, b asset) int { return strings.Compare(a.Name, b.Name) })
	for _, a := range rel.Assets {
		if !strings.HasPrefix(a.Name, "registry-entry-") || !strings.HasSuffix(a.Name, ".json") {
			continue
		}
		found = true
		data, err := output(ctx, dir, "gh", "api", "--hostname", "github.com",
			"-H", "Accept: application/octet-stream",
			fmt.Sprintf("repos/%s/releases/assets/%d", repository, a.ID))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", a.Name, err))
			continue
		}
		e, err := parseEntry(data)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", a.Name, err))
			continue
		}
		bad := e.validate()
		if len(bad) == 0 {
			if a.Name != "registry-entry-"+e.Name+"-"+strings.ReplaceAll(e.Host, "/", "-")+".json" {
				bad = append(bad, fmt.Sprintf("it is the entry of %s %s", e.Name, e.Host))
			}
			if "v"+e.Version != rel.TagName {
				bad = append(bad, fmt.Sprintf("its version is %s, and the release is %s", e.Version, rel.TagName))
			}
			if file, _, _ := strings.Cut(e.Location, "#"); !files[file] {
				bad = append(bad, "its location is not a file of this release: "+e.Location)
			}
		}
		for _, b := range bad {
			problems = append(problems, a.Name+": "+b)
		}
		if len(bad) == 0 {
			entries = append(entries, newEntry{e, data, filepath.ToSlash(e.entryPath())})
		}
	}
	if !found {
		problems = append(problems, fmt.Sprintf("the release %s of %s has no registry entry", rel.TagName, repository))
	}
	return entries, problems
}

// checkAdded runs on the worktree what CI runs on the pull request, but for
// the driver-registry suite.
func checkAdded(ctx context.Context, tree, base, dist string, entries []newEntry) []string {
	byName, problems := load(tree)
	if len(problems) > 0 {
		return problems
	}
	if err := compile(byName, dist); err != nil {
		return []string{err.Error()}
	}
	problems = immutable(tree, base)
	for _, e := range entries {
		if err := fetch(ctx, filepath.Join(tree, e.path)); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", e.path, err))
		}
	}
	return problems
}

// description is the pull request's text.
func description(repository, tag string, entries []newEntry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The registry entries of the release [%s %s](https://github.com/%s/releases/tag/%s), as `registry add` copied them.\n\n",
		repository, tag, repository, tag)
	b.WriteString("| Name | Version | Host | Guests |\n|---|---|---|---|\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", e.Name, e.Version, e.Host, strings.Join(e.Guests, ", "))
	}
	return b.String()
}

// shellLine is a command as it is typed in a shell.
func shellLine(name string, args []string) string {
	line := name
	for _, a := range args {
		if !regexp.MustCompile(`^[A-Za-z0-9_./:@=-]+$`).MatchString(a) {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		line += " " + a
	}
	return line
}

// run runs a command in dir and returns what it printed, trimmed.
func run(ctx context.Context, dir, name string, args ...string) (string, error) {
	out, err := output(ctx, dir, name, args...)
	return strings.TrimSpace(string(out)), err
}

// output runs a command in dir and returns the bytes it printed. Its error
// names the command and has what the command said of it.
func output(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
