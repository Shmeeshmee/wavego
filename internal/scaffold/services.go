package scaffold

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/shared"
)

// ServicesScript is the script that the create and drop lines of a first services.conf name. The repository has to
// write it: wavego knows no database.
const ServicesScript = "scripts/test-services.sh"

// Shareable is a compose service that looks like one the packages of a run could share.
type Shareable struct {
	Name     string
	Database bool  // needs something made for each package; false for a cache
	Ports    []int // its published TCP ports, as the container has them
}

// The words of an image's or a service's name that tell a database or a cache, and those of a tool beside one.
var (
	databaseWords = []string{"db", "database", "postgres", "postgresql", "postgis", "pgvector", "timescaledb", "mysql", "mariadb",
		"percona", "mongo", "mongodb", "mssql", "cockroach", "cockroachdb", "clickhouse", "cassandra", "scylla", "couchdb",
		"neo4j", "elasticsearch", "opensearch"}
	cacheWords = []string{"cache", "redis", "valkey", "keydb", "dragonfly", "memcached"}
	toolWords  = []string{"exporter", "express", "commander", "insight", "admin", "ui", "dashboard", "dashboards", "backup", "migrate", "migrations"}
)

// FindShareable returns the databases and caches of a compose model, the JSON of `docker compose config`, that
// publish a port, sorted by name. It is a guess from the names of images, and of services that are built, for a hint
// and a first file only: a run goes by the repository's file.
func FindShareable(config []byte) ([]Shareable, error) {
	var m struct {
		Services map[string]struct {
			Image       string
			NetworkMode string `json:"network_mode"`
			Ports       []struct {
				Target   int
				Protocol string
			}
		}
	}
	if err := json.Unmarshal(config, &m); err != nil {
		return nil, fmt.Errorf("read the answer of docker compose config: %w", err)
	}
	var out []Shareable
	for _, name := range slices.Sorted(maps.Keys(m.Services)) {
		s := m.Services[name]
		if s.NetworkMode == "host" || strings.HasPrefix(s.NetworkMode, "container:") {
			continue
		}
		of := name
		if s.Image != "" {
			of, _, _ = strings.Cut(s.Image, "@")
			if i := strings.LastIndexByte(of, ':'); i > strings.LastIndexByte(of, '/') {
				of = of[:i]
			}
		}
		words := strings.FieldsFunc(strings.ToLower(of), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
		has := func(list []string) bool {
			return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(list, w) })
		}
		database := has(databaseWords)
		if !database && !has(cacheWords) || has(toolWords) {
			continue
		}
		x := Shareable{Name: name, Database: database}
		for _, p := range s.Ports {
			if (p.Protocol == "" || p.Protocol == "tcp") && p.Target > 0 && !slices.Contains(x.Ports, p.Target) {
				x.Ports = append(x.Ports, p.Target)
			}
		}
		if len(x.Ports) > 0 {
			out = append(out, x)
		}
	}
	return out, nil
}

// WriteServices writes a first services.conf (v2.35 SPEC H1) for the compose file of the checkout at root and returns
// its path and the services it shares. A file that is there is never overwritten.
func WriteServices(root string, d interface {
	ComposeConfig(dir string) ([]byte, error)
}) (path string, found []Shareable, err error) {
	path = filepath.Join(root, filepath.FromSlash(shared.Path))
	exists := fmt.Errorf("init: %s already exists; init does not overwrite it, change it by hand", path)
	if _, err := os.Lstat(path); err == nil {
		return "", nil, exists
	}
	config, err := d.ComposeConfig(root)
	if err != nil {
		return "", nil, fmt.Errorf("init: cannot read the compose file of %s: %w", root, err)
	}
	if found, err = FindShareable(config); err != nil {
		return "", nil, fmt.Errorf("init: %w", err)
	}
	if len(found) == 0 {
		return "", nil, fmt.Errorf("init: found no database or cache with a published port in the compose file of %s; list its port "+
			"under ports: there, or write %s by hand, starting with a line such as \"# shared: db\"", root, shared.Path)
	}
	text := servicesConf(found)
	var names []string
	for _, s := range found {
		names = append(names, s.Name)
	}
	if _, err := shared.Parse([]byte(text), names); err != nil {
		return "", nil, fmt.Errorf("init: the service names of the compose file do not fit in %s: %w; write it by hand", shared.Path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", nil, fmt.Errorf("init: %w", err)
	}
	if err := writeNew(path, text); errors.Is(err, fs.ErrExist) {
		return "", nil, exists
	} else if err != nil {
		return "", nil, fmt.Errorf("init: write %s: %w", path, err)
	}
	return path, found, nil
}

// servicesConf is the text of the file. A line with ## is an example that is switched off. No value of the compose
// file but names and ports goes in: what compose resolved may be a secret.
func servicesConf(found []Shareable) string {
	var names, env []string
	example := found[0]
	for _, s := range found {
		names = append(names, s.Name)
		if s.Database && !example.Database {
			example = s
		}
		for i, p := range s.Ports {
			v := envName(s.Name) + "_ADDR"
			if i > 0 {
				v += "_" + strconv.Itoa(p)
			}
			env = append(env, fmt.Sprintf("# env: %s=127.0.0.1:{port:%s:%d}\n", v, s.Name, p))
		}
	}
	off := "#" // caches alone: a prefix keeps the packages apart, and nothing has to be made
	if example.Database {
		off = ""
	}
	return `# The services that the packages of one wavego run share, so that not every package starts its own.
# Written by "wavego init --services" from the compose file. Read every line, change what does not fit, commit it.
#
# A line with one # and a key is a setting. A line with ## is an example that is switched off, and the rest are notes.
# The file is committed, so it holds no secrets; an env value can use a variable of the environment, as $NAME.
# "wavego doctor" checks the file.

# The compose services that are shared. Take out one whose settings or data the tests change for everybody.
# shared: ` + strings.Join(names, " ") + `

# The variables of a check that uses one of them. The tests must take their addresses from these: the port is a free
# one and not that of the compose file. {name} is the package's own name, such as wgo_demo_1_1, for its
# database or for the prefix of its keys. Use the names your tests read already.
` + strings.Join(env, "") + `# env: TEST_NAME={name}
` + fmt.Sprintf("## env: DATABASE_URL=<scheme>://<user>:<password>@127.0.0.1:{port:%s:%d}/{name}\n", example.Name, example.Ports[0]) + `
# The commands that make and remove what one package needs, such as its database. They run from the worktree with the
# variables above. wavego does not write the script: it has to exist before a run.
#` + off + ` create: ` + ServicesScript + ` create {name}
#` + off + ` drop: ` + ServicesScript + ` drop {name}

# A command that runs once for the whole run before the first create, such as one that makes a migrated template.
## prepare: ` + ServicesScript + ` template
`
}

// envName is a service's name as the start of a variable's.
func envName(service string) string {
	s := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToUpper(service))
	if s[0] >= '0' && s[0] <= '9' {
		s = "_" + s
	}
	return s
}
