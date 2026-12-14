package main

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// version is a semantic version without build metadata, which the registry
// does not accept: two entries must not differ only by it.
type version struct {
	num [3]int
	pre []string
}

var versionRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

func parseVersion(s string) (version, error) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return version{}, errors.New("want a semantic version, <major>.<minor>.<patch>[-<pre-release>], with no v and no build metadata")
	}
	var v version
	for i := range v.num {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return version{}, err
		}
		v.num[i] = n
	}
	if m[4] != "" {
		v.pre = strings.Split(m[4][1:], ".")
	}
	return v, nil
}

// compare orders versions as semantic versioning does: -1, 0 or 1.
func (v version) compare(o version) int {
	for i := range v.num {
		if v.num[i] != o.num[i] {
			return sign(v.num[i] - o.num[i])
		}
	}
	if len(v.pre) == 0 || len(o.pre) == 0 {
		return sign(len(o.pre) - len(v.pre)) // a release is newer than its pre-releases
	}
	for i := 0; i < len(v.pre) && i < len(o.pre); i++ {
		a, b := v.pre[i], o.pre[i]
		an, aerr := strconv.Atoi(a)
		bn, berr := strconv.Atoi(b)
		switch {
		case aerr == nil && berr == nil:
			if an != bn {
				return sign(an - bn)
			}
		case aerr == nil:
			return -1 // a number is older than a word
		case berr == nil:
			return 1
		case a != b:
			return strings.Compare(a, b)
		}
	}
	return sign(len(v.pre) - len(o.pre))
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}
