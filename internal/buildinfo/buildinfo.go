// Package buildinfo says which build of wavego is running: the module version when there is one, the
// version-control revision, its commit time and whether the tree was modified, all read from the binary
// itself (runtime/debug.ReadBuildInfo), so no build flag is needed. A build may still name its version with
// -ldflags "-X github.com/Shmeeshmee/wavego/internal/buildinfo.version=..."; make build, make install and
// make release pass a version there, and that name comes before the module version. Without it, a build by
// `go install github.com/Shmeeshmee/wavego/cmd/wavego@v1.0.0` shows the module version v1.0.0, and a build
// from a checkout, whose module version is (devel) or a pseudo-version, shows dev with its revision.
package buildinfo

import (
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

// Info is one build of wavego.
type Info struct {
	Version  string    `json:"version"`  // "v2.6", "v2.6+3" past the tag, or "dev" without a tag or released version
	Revision string    `json:"revision"` // the full commit hash; empty when built without version control
	Time     time.Time `json:"time"`     // the commit time; zero when unknown
	Dirty    bool      `json:"dirty"`    // the tree had changes not committed
}

// Dev is the version of a build without a released module version.
const Dev = "dev"

// ShortRevision is how many characters of the revision Short and Line show.
const ShortRevision = 12

// version is the version the build names with -ldflags -X; empty when it names none. Get prefers it to the
// module version.
var version string

// readBuildInfo is debug.ReadBuildInfo; tests replace it.
var readBuildInfo = debug.ReadBuildInfo

// Get returns the build of the running binary.
func Get() Info {
	i := Info{Version: Dev}
	if bi, ok := readBuildInfo(); ok {
		i = FromBuild(bi)
	}
	return i.withDescribe(version)
}

// describe matches the output of git describe past a tag: the tag, the commits since it and the abbreviated
// hash, as in v2.6-3-ga1b2c3d.
var describe = regexp.MustCompile(`^(.+)-(\d+)-g([0-9a-f]{4,40})$`)

// bareHash matches git describe --always without a reachable tag: the abbreviated hash alone.
var bareHash = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// withDescribe applies the version a build names with -X, which is normally the output of
// `git describe --tags --always --dirty`:
//
//	v2.6                   the version v2.6
//	v2.6-3-ga1b2c3d        the version v2.6+3 (three commits past the tag); the hash is the revision
//	v2.6-3-ga1b2c3d-dirty  the same, built from a modified tree
//	a1b2c3d                no tag: dev, with that hash as the revision
//	(empty)                nothing changes
//
// The revision of the build information is kept when there is one: it is the full hash. Any other value is
// taken as the version as it is, such as v2.6.0.
func (i Info) withDescribe(v string) Info {
	v = strings.TrimSpace(v)
	if v == "" {
		return i
	}
	if rest, ok := strings.CutSuffix(v, "-dirty"); ok && rest != "" {
		v = rest
		i.Dirty = true
	}
	hash := ""
	switch m := describe.FindStringSubmatch(v); {
	case m != nil:
		i.Version, hash = m[1]+"+"+m[2], m[3]
	case bareHash.MatchString(v):
		i.Version, hash = Dev, v
	default:
		i.Version = v
	}
	if i.Revision == "" {
		i.Revision = hash
	}
	return i
}

// pseudo matches a Go pseudo-version, which only repeats the revision: v0.0.0-20261209095049-a1b2c3d4e5f6.
var pseudo = regexp.MustCompile(`-(\d+\.)?\d{14}-[0-9a-f]{12}$`)

// FromBuild reads an Info out of the build information of a binary.
func FromBuild(bi *debug.BuildInfo) Info {
	i := Info{Version: Dev}
	if bi == nil {
		return i
	}
	v, _, _ := strings.Cut(bi.Main.Version, "+")
	if v != "" && v != "(devel)" && !pseudo.MatchString(v) {
		i.Version = v
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			i.Revision = s.Value
		case "vcs.time":
			if t, err := time.Parse(time.RFC3339, s.Value); err == nil {
				i.Time = t.UTC()
			}
		case "vcs.modified":
			i.Dirty = s.Value == "true"
		}
	}
	return i
}

// rev is the short revision with "+dirty" for a modified tree; empty when the revision is unknown.
func (i Info) rev() string {
	if i.Revision == "" {
		return ""
	}
	r := i.Revision
	if len(r) > ShortRevision {
		r = r[:ShortRevision]
	}
	if i.Dirty {
		r += "+dirty"
	}
	return r
}

func (i Info) version() string {
	if i.Version == "" {
		return Dev
	}
	return i.Version
}

// Short is the version and the short revision: "v2.6 (a1b2c3d4e5f6)", "v2.6+3 (a1b2c3d4e5f6)" three commits
// past the tag, or "dev (a1b2c3d4e5f6+dirty)"; just the version when the revision is unknown.
func (i Info) Short() string {
	if r := i.rev(); r != "" {
		return i.version() + " (" + r + ")"
	}
	return i.version()
}

// Line is the one line of `wavego version`: "wavego v2.1.0 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)".
func (i Info) Line() string {
	r := i.rev()
	if r == "" {
		return "wavego " + i.version() + " (no revision: built outside version control)"
	}
	if !i.Time.IsZero() {
		r += ", " + i.Time.UTC().Format("2006-01-02 15:04 UTC")
	}
	return "wavego " + i.version() + " (" + r + ")"
}
