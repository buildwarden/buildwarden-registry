package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const digest = "#sha256:0000000000000000000000000000000000000000000000000000000000000000"

func finch(version string) Entry {
	return Entry{
		Name: "finch", Version: version, SpecVersion: []int{1},
		Host: "darwin/arm64", Guests: []string{"container:linux/arm64"},
		External: &External{Executables: []string{"finch"}, Instructions: "https://example.com/finch"},
		Location: "https://example.com/warden-driver-container-darwin-arm64" + digest,
	}
}

func put(t *testing.T, root string, e Entry, path string) {
	t.Helper()
	if path == "" {
		path = e.entryPath()
	}
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(path, e); err != nil {
		t.Fatal(err)
	}
}

func TestValidate(t *testing.T) {
	if bad := finch("0.2.0").validate(); len(bad) != 0 {
		t.Fatalf("a valid entry: %v", bad)
	}
	cases := map[string]func(*Entry){
		"name":                  func(e *Entry) { e.Name = "Finch" },
		"version":               func(e *Entry) { e.Version = "v0.2" },
		"spec_version":          func(e *Entry) { e.SpecVersion = nil },
		"host":                  func(e *Entry) { e.Host = "darwin-arm64" },
		"guests":                func(e *Entry) { e.Guests = nil },
		"guest":                 func(e *Entry) { e.Guests = []string{"linux"} },
		"relay.forms":           func(e *Entry) { e.Relay = &Relay{SpecVersion: []int{1}} },
		"external.executables":  func(e *Entry) { e.External.Executables = []string{"/usr/bin/finch"} },
		"external.instructions": func(e *Entry) { e.External.Instructions = "http://example.com" },
		"location":              func(e *Entry) { e.Location = "/tmp/driver" },
		"digest":                func(e *Entry) { e.Location = "https://example.com/driver" },
		"yanked":                func(e *Entry) { s := " "; e.Yanked = &s },
	}
	for want, change := range cases {
		e := finch("0.2.0")
		change(&e)
		bad := strings.Join(e.validate(), "\n")
		if !strings.Contains(bad, want) {
			t.Errorf("%s: got %q", want, bad)
		}
	}
}

func TestParseRefusesUnknownField(t *testing.T) {
	if _, err := parseEntry([]byte(`{"name":"finch","contract":[1]}`)); err == nil {
		t.Fatal("an unknown field was accepted")
	}
}

func TestVersionOrder(t *testing.T) {
	order := []string{"0.2.0-alpha", "0.2.0-alpha.1", "0.2.0-alpha.beta", "0.2.0-rc.1", "0.2.0", "0.10.0", "1.0.0"}
	for i := 1; i < len(order); i++ {
		a, err := parseVersion(order[i-1])
		if err != nil {
			t.Fatal(err)
		}
		b, _ := parseVersion(order[i])
		if a.compare(b) != -1 || b.compare(a) != 1 {
			t.Errorf("%s is not older than %s", order[i-1], order[i])
		}
	}
	for _, s := range []string{"v1.0.0", "1.0", "1.0.0+build", "01.0.0"} {
		if _, err := parseVersion(s); err == nil {
			t.Errorf("%s was accepted", s)
		}
	}
}

func TestLoadAndCompile(t *testing.T) {
	root := t.TempDir()
	put(t, root, finch("0.2.0"), "")
	put(t, root, finch("0.10.0"), "")
	put(t, root, finch("0.3.0"), "drivers/finch/0.3.0/linux-amd64.json") // not where its host says

	byName, problems := load(root)
	if len(problems) != 1 || !strings.Contains(problems[0], "belongs in") {
		t.Fatalf("problems: %v", problems)
	}
	out := filepath.Join(root, "dist")
	if err := compile(byName, out); err != nil {
		t.Fatal(err)
	}
	var f DriverFile
	data, _ := os.ReadFile(filepath.Join(out, "drivers", "finch.json"))
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if f.RegistryVersion != 1 || len(f.Entries) != 2 || f.Entries[0].Version != "0.10.0" {
		t.Fatalf("compiled: %+v", f)
	}
	var n NamesFile
	data, _ = os.ReadFile(filepath.Join(out, "drivers.json"))
	if err := json.Unmarshal(data, &n); err != nil || len(n.Names) != 1 || n.Names[0] != "finch" {
		t.Fatalf("names: %+v %v", n, err)
	}
}

func TestImmutable(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	a, b, c := finch("0.1.0"), finch("0.2.0"), finch("0.3.0")
	put(t, root, a, "")
	put(t, root, b, "")
	put(t, root, c, "")
	git("add", ".")
	git("commit", "-q", "-m", "base")

	reason := "boots no guest"
	a.Yanked = &reason
	put(t, root, a, "") // allowed
	b.Guests = []string{"container:linux/amd64"}
	put(t, root, b, "")                           // not allowed
	os.Remove(filepath.Join(root, c.entryPath())) // not allowed
	put(t, root, finch("0.4.0"), "")              // new

	problems := immutable(root, "HEAD")
	got := strings.Join(problems, "\n")
	if len(problems) != 2 || !strings.Contains(got, "0.2.0") || !strings.Contains(got, "0.3.0") {
		t.Fatalf("problems: %v", problems)
	}
}
