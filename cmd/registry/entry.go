package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// RegistryVersion is the version of the file format a client reads.
const RegistryVersion = 1

// Entry is one released build of one driver for one host platform: the
// driver's own statement (what its describe prints) plus where to fetch it.
type Entry struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	SpecVersion []int     `json:"spec_version"`
	Host        string    `json:"host"`
	Guests      []string  `json:"guests"`
	Relay       *Relay    `json:"relay,omitempty"`
	External    *External `json:"external,omitempty"`
	Location    string    `json:"location"`
	Yanked      *string   `json:"yanked,omitempty"`
}

// Relay is what a driver can launch of the relay's release forms.
type Relay struct {
	Forms       []string `json:"forms"`
	SpecVersion []int    `json:"spec_version"`
}

// External is what must be on the host that warden does not install.
type External struct {
	Executables  []string `json:"executables,omitempty"`
	Services     []string `json:"services,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
}

// DriverFile is drivers/<name>.json, every entry of one driver.
type DriverFile struct {
	RegistryVersion int     `json:"registry_version"`
	Name            string  `json:"name"`
	Entries         []Entry `json:"entries"`
}

// NamesFile is drivers.json, the names this registry has.
type NamesFile struct {
	RegistryVersion int      `json:"registry_version"`
	Names           []string `json:"names"`
}

var (
	nameRE     = regexp.MustCompile(`^[a-z][a-z0-9]{0,31}$`)
	platformRE = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)
	guestRE    = regexp.MustCompile(`^(vm|container):[a-z0-9]+/[a-z0-9]+$`)
	wordRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	digestRE   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// parseEntry decodes one entry, refusing a field it does not know and
// anything after the object.
func parseEntry(data []byte) (Entry, error) {
	var e Entry
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		return e, err
	}
	if dec.More() {
		return e, errors.New("more than one JSON value")
	}
	return e, nil
}

// validate returns everything wrong with an entry, as this registry requires
// it: stricter than the format, which allows a path and no digest.
func (e Entry) validate() []string {
	var bad []string
	add := func(format string, a ...any) { bad = append(bad, fmt.Sprintf(format, a...)) }
	if !nameRE.MatchString(e.Name) {
		add("name %q: want a lowercase letter, then up to 31 lowercase letters and digits", e.Name)
	}
	if _, err := parseVersion(e.Version); err != nil {
		add("version %q: %v", e.Version, err)
	}
	checkVersions := func(field string, vs []int) {
		if len(vs) == 0 {
			add("%s: want at least one version", field)
		}
		for _, v := range vs {
			if v < 1 {
				add("%s: %d is not a version", field, v)
			}
		}
	}
	checkVersions("spec_version", e.SpecVersion)
	if !platformRE.MatchString(e.Host) {
		add("host %q: want <os>/<arch>", e.Host)
	}
	if len(e.Guests) == 0 {
		add("guests: want at least one")
	}
	for _, g := range e.Guests {
		if !guestRE.MatchString(g) {
			add("guest %q: want vm:<os>/<arch> or container:<os>/<arch>, written in full", g)
		}
	}
	if r := e.Relay; r != nil {
		if len(r.Forms) == 0 {
			add("relay.forms: want at least one")
		}
		for _, f := range r.Forms {
			if !wordRE.MatchString(f) {
				add("relay.forms: %q is not a form name", f)
			}
		}
		checkVersions("relay.spec_version", r.SpecVersion)
	}
	if x := e.External; x != nil {
		for _, n := range x.Executables {
			if !wordRE.MatchString(n) {
				add("external.executables: %q is not a program name", n)
			}
		}
		for _, n := range x.Services {
			if !wordRE.MatchString(n) {
				add("external.services: %q is not a service name", n)
			}
		}
		if x.Instructions != "" {
			if u, err := url.Parse(x.Instructions); err != nil || u.Scheme != "https" || u.Host == "" {
				add("external.instructions %q: want an https URL", x.Instructions)
			}
		}
	}
	if u, err := url.Parse(e.Location); err != nil || u.Scheme != "https" || u.Host == "" {
		add("location %q: want an https URL", e.Location)
	} else if !digestRE.MatchString(u.Fragment) {
		add("location: want the file's digest as its fragment, #sha256:<64 hex digits>")
	}
	if e.Yanked != nil && strings.TrimSpace(*e.Yanked) == "" {
		add("yanked: want the reason")
	}
	return bad
}

// entryPath is where an entry's file belongs under the registry's root.
func (e Entry) entryPath() string {
	return filepath.Join("drivers", e.Name, e.Version, strings.ReplaceAll(e.Host, "/", "-")+".json")
}

// load reads every entry under root/drivers and returns them by driver name,
// with every problem found. The file system is what keeps a name, version and
// host to one entry, so an entry must be in the file its content names.
func load(root string) (map[string][]Entry, []string) {
	byName := map[string][]Entry{}
	var problems []string
	paths, _ := filepath.Glob(filepath.Join(root, "drivers", "*", "*", "*"))
	sort.Strings(paths)
	for _, p := range paths {
		rel, _ := filepath.Rel(root, p)
		data, err := os.ReadFile(p)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", rel, err))
			continue
		}
		e, err := parseEntry(data)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", rel, err))
			continue
		}
		bad := e.validate()
		if len(bad) == 0 && e.entryPath() != rel {
			bad = append(bad, fmt.Sprintf("its content belongs in %s", e.entryPath()))
		}
		for _, b := range bad {
			problems = append(problems, fmt.Sprintf("%s: %s", rel, b))
		}
		if len(bad) == 0 {
			byName[e.Name] = append(byName[e.Name], e)
		}
	}
	return byName, problems
}

// compile writes the files a client reads: out/drivers.json and
// out/drivers/<name>.json, entries newest first.
func compile(byName map[string][]Entry, out string) error {
	if err := os.MkdirAll(filepath.Join(out, "drivers"), 0o755); err != nil {
		return err
	}
	names := make([]string, 0, len(byName))
	for name, entries := range byName {
		names = append(names, name)
		sort.Slice(entries, func(i, j int) bool {
			a, _ := parseVersion(entries[i].Version)
			b, _ := parseVersion(entries[j].Version)
			if c := a.compare(b); c != 0 {
				return c > 0
			}
			return entries[i].Host < entries[j].Host
		})
		f := DriverFile{RegistryVersion: RegistryVersion, Name: name, Entries: entries}
		if err := writeJSON(filepath.Join(out, "drivers", name+".json"), f); err != nil {
			return err
		}
	}
	sort.Strings(names)
	return writeJSON(filepath.Join(out, "drivers.json"), NamesFile{RegistryVersion: RegistryVersion, Names: names})
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
