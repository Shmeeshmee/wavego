package web

import (
	"encoding/json"
	"hash/fnv"
	"html/template"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// paletteFuncs gives templates the project colours as projectColor (#rrggbb), projectClass (p0 to p11, the class that
// sets --c in style.css) and palette. pageTemplate puts the server's assigned colours in place of the hashed ones.
var paletteFuncs = template.FuncMap{"projectColor": ProjectColor, "palette": Palette,
	"projectClass": func(p string) string { return dotClass(ProjectColor(p)) }}

// projectColors are twelve colours that read on the dark page and are told apart from each other and from the
// status colours (done, running, waiting, failed). static/app.js holds the same table in the same order, and
// static/style.css the same values as --p0 to --p11; a test keeps the three equal.
var projectColors = [...]string{
	"#f472b6", // pink
	"#ff7f2a", // orange
	"#e9f56b", // citron
	"#a3e635", // lime
	"#b5e3a1", // sage
	"#2dd4bf", // teal
	"#22d3ee", // cyan
	"#8b7cf6", // iris
	"#c084fc", // purple
	"#e879f9", // fuchsia
	"#d6b88a", // tan
	"#fca5a5", // salmon
}

// ProjectColor is the colour of a project: a #rrggbb from the palette, stable for a name. It is the 32-bit
// FNV-1a hash of the name's UTF-8 bytes, mixed by mix32, modulo twelve, which wavego.color in static/app.js computes the same way,
// so a project has one colour on every page, in every chart and on every machine.
func ProjectColor(project string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(project))
	return projectColors[mix32(h.Sum32())%uint32(len(projectColors))]
}

// mix32 spreads the bits of a hash (the 32-bit finaliser of MurmurHash3), so names that differ only at the end
// still land on different colours.
func mix32(h uint32) uint32 {
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return h
}

// Palette is the project colours, in order.
func Palette() []string { return append([]string(nil), projectColors[:]...) }

// ProjectColors assigns the projects their colours, so no two share one: sorted by name, each gets its hashed
// colour, or the next free one of the palette when that is taken. After twelve projects the colours repeat.
func ProjectColors(projects []string) map[string]string {
	names := slices.Clone(projects)
	slices.Sort(names)
	names = slices.Compact(names)
	out := make(map[string]string, len(names))
	taken := map[string]bool{}
	for _, p := range names {
		if len(taken) == len(projectColors) {
			clear(taken)
		}
		i := slices.Index(projectColors[:], ProjectColor(p))
		for taken[projectColors[i]] {
			i = (i + 1) % len(projectColors)
		}
		out[p] = projectColors[i]
		taken[projectColors[i]] = true
	}
	return out
}

// colorCache keeps the assigned colours for colorsFor, as the history is read to find the projects.
type colorCache struct {
	mu   sync.Mutex
	at   time.Time
	m    map[string]string
	json string
}

const colorsFor = 5 * time.Second

// projectColors are the colours of the store's projects, and the same as JSON for the layout. The map is
// replaced, never changed: it may be read without a lock.
func (s *Server) projectColors() (map[string]string, string) {
	c := &s.colors
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m != nil && time.Since(c.at) < colorsFor {
		return c.m, c.json
	}
	c.at, c.m, c.json = time.Now(), ProjectColors(s.projectNames()), "{}"
	if b, err := json.Marshal(c.m); err == nil {
		c.json = string(b)
	}
	return c.m, c.json
}

// projectNames are the projects of the history and those with a folder in the store. A history that does not
// read gives fewer names, and those left out keep their hashed colour.
func (s *Server) projectNames() []string {
	var names []string
	if runs, err := s.st.Runs(core.RunFilter{}); err == nil {
		for _, r := range runs {
			names = append(names, r.Project)
		}
	}
	if h, ok := s.st.(homed); ok {
		dirs, _ := os.ReadDir(filepath.Join(h.Home(), "projects"))
		for _, d := range dirs {
			if d.IsDir() {
				names = append(names, d.Name())
			}
		}
	}
	return slices.DeleteFunc(names, func(p string) bool { return p == "" })
}

// color is the colour of a project on this server's pages: its assigned one, or the hashed one of a project the
// store does not know. Go code of a page uses it instead of ProjectColor; templates use projectColor or projectClass.
func (s *Server) color(project string) string {
	m, _ := s.projectColors()
	if c, ok := m[project]; ok {
		return c
	}
	return ProjectColor(project)
}
