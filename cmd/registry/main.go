// Command registry checks and compiles BuildWarden's driver registry.
//
//	registry check                 every entry under drivers/ is valid
//	registry compile -out <dir>    check, then write the files a client reads
//	registry immutable -base <ref> no entry changed since <ref> but to be yanked
//	registry fetch <entry>...      each entry's location gives its digest
//	registry add [-base <branch>] <owner>/<repository> <tag>
//	                               a pull request with the entries of a driver's release
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"reflect"
	"strings"
	"time"
)

const addUsage = "add [-base <branch>] <owner>/<repository> <tag>"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: registry check | compile -out <dir> | immutable -base <ref> | fetch <entry>... | "+addUsage)
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	root := fs.String("root", ".", "the registry's root directory")
	var problems []string
	switch os.Args[1] {
	case "check":
		fs.Parse(os.Args[2:])
		_, problems = load(*root)
	case "compile":
		out := fs.String("out", "dist", "the directory to write")
		fs.Parse(os.Args[2:])
		var byName map[string][]Entry
		if byName, problems = load(*root); len(problems) == 0 {
			if err := compile(byName, *out); err != nil {
				problems = []string{err.Error()}
			}
		}
	case "immutable":
		base := fs.String("base", "origin/main", "the commit to compare with")
		fs.Parse(os.Args[2:])
		problems = immutable(*root, *base)
	case "fetch":
		fs.Parse(os.Args[2:])
		for _, p := range fs.Args() {
			if err := fetch(context.Background(), p); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", p, err))
			}
		}
	case "add":
		base := fs.String("base", publishingBranch, "the branch to add the release to")
		fs.Parse(os.Args[2:])
		if fs.NArg() != 2 || !repositoryRE.MatchString(fs.Arg(0)) {
			fmt.Fprintln(os.Stderr, "usage: registry "+addUsage)
			os.Exit(2)
		}
		// Interrupted, it still removes its worktree.
		ctx, done := signal.NotifyContext(context.Background(), os.Interrupt)
		problems = add(ctx, *root, *base, fs.Arg(0), fs.Arg(1), os.Stdout)
		done()
	default:
		problems = []string{"unknown command " + os.Args[1]}
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, "ERROR:", p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}

// immutable reports each entry that base has and the working tree changed in
// anything but yanked, or removed.
func immutable(root, base string) []string {
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := git("diff", "--name-status", "--no-renames", base, "--", "drivers")
	if err != nil {
		return []string{fmt.Sprintf("git diff %s: %v", base, err)}
	}
	var problems []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		status, path, ok := strings.Cut(line, "\t")
		if !ok || status == "A" {
			continue
		}
		if status == "D" {
			problems = append(problems, path+": an entry is never removed; yank it instead")
			continue
		}
		old, err := git("show", base+":"+path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: git show: %v", path, err))
			continue
		}
		data, err := os.ReadFile(root + "/" + path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		was, err1 := parseEntry([]byte(old))
		now, err2 := parseEntry(data)
		if err1 != nil || err2 != nil {
			continue // check reports an entry that does not parse
		}
		was.Yanked, now.Yanked = nil, nil
		if !reflect.DeepEqual(was, now) {
			problems = append(problems, path+": an entry is immutable; only yanked may change. Release a new version")
		}
	}
	return problems
}

// fetch downloads an entry's location and compares its digest.
func fetch(ctx context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	e, err := parseEntry(data)
	if err != nil {
		return err
	}
	u, err := url.Parse(e.Location)
	if err != nil {
		return err
	}
	want := strings.TrimPrefix(u.Fragment, "sha256:")
	u.Fragment = ""
	client := &http.Client{Timeout: 10 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", u, resp.Status)
	}
	h := sha256.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s: sha256 is %s, the entry says %s", u, got, want)
	}
	return nil
}
