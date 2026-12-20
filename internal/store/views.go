package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// viewsFile keeps the saved views of the Overview (v2.0 SPEC §5).
const viewsFile = "views.json"

// MaxViewName is how many characters a view's name may have.
const MaxViewName = 40

// maxViewField is how many bytes the other fields of a view may have: a filter text, a range or a bucket.
const maxViewField = 2000

// ErrViewRefused is what errors.Is finds in an error of SaveView or RemoveView that refuses the request
// itself (a bad name, one view too many, a name no view has), as against a failure to read or write the file.
var ErrViewRefused = errors.New("saved view refused")

// refused is a refusal: its message is the reason, a sentence for a person.
type refused struct{ msg string }

func (e refused) Error() string        { return e.msg }
func (e refused) Is(target error) bool { return target == ErrViewRefused }

func refusef(format string, a ...any) error { return refused{fmt.Sprintf(format, a...)} }

// viewJSON is one view as views.json keeps it.
type viewJSON struct {
	Name   string `json:"name"`
	Query  string `json:"query,omitempty"`
	Range  string `json:"range,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Bucket string `json:"bucket,omitempty"`
}

func (s *Store) viewsPath() string { return filepath.Join(s.home, viewsFile) }

// readViews reads views.json; a missing file holds no views, one that does not decode is an error (it is not
// replaced, so a person can look at it).
func (s *Store) readViews() ([]core.View, error) {
	b, err := os.ReadFile(s.viewsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", viewsFile, err)
	}
	var list []viewJSON
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s does not decode (%v); move it aside to start again with no saved views", s.viewsPath(), err)
	}
	out := make([]core.View, 0, len(list))
	for _, v := range list {
		out = append(out, core.View(v))
	}
	return out, nil
}

// writeViews replaces views.json, sorted by name; the caller holds the lock.
func (s *Store) writeViews(vs []core.View) error {
	sortViews(vs)
	list := make([]viewJSON, 0, len(vs))
	for _, v := range vs {
		list = append(list, viewJSON(v))
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if s.opt.NoSync { // tests and seeds: the same temporary file and rename, without the fsync
		tmp := s.viewsPath() + ".tmp"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, s.viewsPath())
	}
	return s.replaceFile(s.viewsPath(), b)
}

func sortViews(vs []core.View) {
	sort.SliceStable(vs, func(i, j int) bool {
		a, b := strings.ToLower(vs[i].Name), strings.ToLower(vs[j].Name)
		if a != b {
			return a < b
		}
		return vs[i].Name < vs[j].Name
	})
}

// CheckViewName says why name cannot name a view, or nil: it needs 1 to MaxViewName characters, not only
// spaces, and no control character.
func CheckViewName(name string) error {
	n := strings.TrimSpace(name)
	if n == "" {
		return refusef("a view needs a name")
	}
	if !utf8.ValidString(n) {
		return refusef("the name of a view must be text")
	}
	if c := utf8.RuneCountInString(n); c > MaxViewName {
		return refusef("the name of a view may have at most %d characters, not %d", MaxViewName, c)
	}
	for _, r := range n {
		if unicode.IsControl(r) {
			return refusef("the name of a view may not hold a line break, a tab or another control character")
		}
	}
	return nil
}

// checkView checks every field of v and returns it trimmed.
func checkView(v core.View) (core.View, error) {
	if err := CheckViewName(v.Name); err != nil {
		return v, err
	}
	v.Name = strings.TrimSpace(v.Name)
	for _, f := range []struct{ what, val string }{{"filter", v.Query}, {"range", v.Range}, {"from", v.From}, {"to", v.To}, {"bucket", v.Bucket}} {
		if len(f.val) > maxViewField {
			return v, refusef("the %s of a view may have at most %d bytes, not %d", f.what, maxViewField, len(f.val))
		}
		if !utf8.ValidString(f.val) {
			return v, refusef("the %s of a view must be text", f.what)
		}
	}
	v.Query, v.Range, v.From, v.To, v.Bucket = strings.TrimSpace(v.Query), strings.TrimSpace(v.Range),
		strings.TrimSpace(v.From), strings.TrimSpace(v.To), strings.TrimSpace(v.Bucket)
	switch v.Bucket {
	case "", "hour", "day", "week":
	default:
		return v, refusef("the steps of a view are hour, day or week, not %q", v.Bucket)
	}
	return v, nil
}

// Views returns the saved views of the Overview, by name.
func (q query) Views() ([]core.View, error) {
	vs, err := q.s.readViews()
	if err != nil {
		return nil, err
	}
	sortViews(vs)
	return vs, nil
}

// SaveView keeps a view, replacing one of the same name; it refuses a bad name and a view past
// core.MaxViews.
func (q query) SaveView(v core.View) error {
	v, err := checkView(v)
	if err != nil {
		return err
	}
	unlock, err := q.s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	vs, err := q.s.readViews()
	if err != nil {
		return err
	}
	for i := range vs {
		if vs[i].Name == v.Name {
			vs[i] = v
			return q.s.writeViews(vs)
		}
	}
	if len(vs) >= core.MaxViews {
		return refusef("there are %d saved views already, the most kept; remove one first", len(vs))
	}
	return q.s.writeViews(append(vs, v))
}

// RemoveView forgets the view of that name; a name no view has is an error.
func (q query) RemoveView(name string) error {
	name = strings.TrimSpace(name)
	unlock, err := q.s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	vs, err := q.s.readViews()
	if err != nil {
		return err
	}
	for i := range vs {
		if vs[i].Name == name {
			return q.s.writeViews(append(vs[:i], vs[i+1:]...))
		}
	}
	return refusef("no saved view is named %q", name)
}
