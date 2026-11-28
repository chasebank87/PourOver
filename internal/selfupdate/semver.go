package selfupdate

import (
	"strconv"
	"strings"
)

// semver is a parsed MAJOR.MINOR.PATCH[-PRERELEASE][+BUILD] version.
type semver struct {
	core [3]uint64
	pre  []string // dot-separated prerelease identifiers; nil for a release
}

// parseSemver parses a version string with an optional leading "v".
// One to three numeric core components are accepted ("1", "1.2", "1.2.3");
// missing components are zero. Build metadata ("+...") is ignored.
func parseSemver(s string) (semver, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if s == "" {
		return semver{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var v semver
	core := s
	if i := strings.IndexByte(s, '-'); i >= 0 {
		core = s[:i]
		pre := s[i+1:]
		if pre == "" {
			return semver{}, false
		}
		v.pre = strings.Split(pre, ".")
		for _, id := range v.pre {
			if id == "" {
				return semver{}, false
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return semver{}, false
	}
	for i, p := range parts {
		n, ok := parseUint(p)
		if !ok {
			return semver{}, false
		}
		v.core[i] = n
	}
	return v, true
}

func parseUint(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// compare returns -1, 0, or 1 following SemVer 2.0 precedence rules.
func (a semver) compare(b semver) int {
	for i := range a.core {
		if a.core[i] != b.core[i] {
			if a.core[i] < b.core[i] {
				return -1
			}
			return 1
		}
	}
	// A release sorts after any prerelease of the same core version.
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		if c := comparePreID(a.pre[i], b.pre[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(a.pre) < len(b.pre):
		return -1
	case len(a.pre) > len(b.pre):
		return 1
	}
	return 0
}

// comparePreID compares prerelease identifiers: numeric ones numerically,
// numeric before alphanumeric, alphanumeric ones lexically (ASCII).
func comparePreID(a, b string) int {
	an, aNum := parseUint(a)
	bn, bNum := parseUint(b)
	switch {
	case aNum && bNum:
		switch {
		case an < bn:
			return -1
		case an > bn:
			return 1
		}
		return 0
	case aNum:
		return -1
	case bNum:
		return 1
	}
	return strings.Compare(a, b)
}

// IsReleaseVersion reports whether v parses as a semantic version. Development
// builds ("dev"), empty strings, and other non-semver values return false.
func IsReleaseVersion(v string) bool {
	_, ok := parseSemver(v)
	return ok
}

// isNewer reports whether latest is strictly newer than current by SemVer
// precedence. It returns false when either side is not a semantic version.
func isNewer(latest, current string) bool {
	l, ok := parseSemver(latest)
	if !ok {
		return false
	}
	c, ok := parseSemver(current)
	if !ok {
		return false
	}
	return l.compare(c) > 0
}
