package config

import (
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// canonicalSemver returns v in golang.org/x/mod/semver's "v"-prefixed form.
// ok is false unless v is a complete semantic version (MAJOR.MINOR.PATCH,
// optional pre-release and build metadata, optional leading "v").
func canonicalSemver(v string) (string, bool) {
	c := "v" + strings.TrimPrefix(v, "v")
	// Canonical fills in a missing minor or patch and drops build metadata,
	// so a shorthand like "2" no longer matches after adding the build back.
	if !semver.IsValid(c) || semver.Canonical(c)+semver.Build(c) != c {
		return "", false
	}
	return c, true
}

// ClientVersionBelow reports whether clientVersion is a semantic version lower
// than minVersion. It is false when either is empty or does not parse, so a
// development build such as "dev" is never reported as outdated.
func ClientVersionBelow(clientVersion, minVersion string) bool {
	c, ok := canonicalSemver(clientVersion)
	if !ok {
		return false
	}
	m, ok := canonicalSemver(minVersion)
	return ok && semver.Compare(c, m) < 0
}

func validateMinClientVersion(cfg Config) error {
	v := cfg.Agent.MinClientVersion
	if _, ok := canonicalSemver(v); v != "" && !ok {
		return fmt.Errorf("agent.minClientVersion %q is not a semantic version (MAJOR.MINOR.PATCH, e.g. 1.4.0)", v)
	}
	return nil
}
