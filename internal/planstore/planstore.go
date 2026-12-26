// Package planstore keeps plans outside every repository, under $WAVEGO_HOME/projects/<project>/plans/<name>/
// (v1.9 SPEC §2). Nothing of a stored plan is ever written into a checkout, a worktree or a commit.
package planstore

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Store is the plan store of one wavego home.
type Store struct {
	home string
}

// Open returns the store under home ($WAVEGO_HOME).
func Open(home string) *Store { return &Store{home: home} }

// FileInfo is one file of a stored plan.
type FileInfo struct {
	Name  string // relative to the plan, slash form
	Bytes int64
}

// Info describes a stored plan.
type Info struct {
	Project, Name string
	Title         string // of its RUN.tsv, as written; "" when it has none or does not load
	Files         []FileInfo
	PutAt         time.Time
	Packages      int
	Batches       [][]string
}

// Problem is one thing wrong with a plan being put, in the file it is in.
type Problem struct{ File, Message string }

// The errors of the store.
var (
	ErrNotFound = errors.New("no such stored plan")
	ErrInUse    = errors.New("the stored plan has an active or waiting run")
)

// MaxName is the longest name of a stored plan, in characters.
const MaxName = 64

// ValidName checks the name of a stored plan: lowercase letters, digits, ".", "-" and "_", at most 64
// characters, not starting with a dot (SPEC §2). A name ending in ".prev" is refused too: that is the name the
// store keeps the previous version under, and so is one starting with the prefix of a plan being written.
func ValidName(name string) error {
	if name == "" {
		return errors.New("a plan needs a name: use lowercase letters, digits, '.', '-' or '_', such as v1.9")
	}
	if len(name) > MaxName {
		return fmt.Errorf("the plan name %q is %d characters long; use at most %d", name, len(name), MaxName)
	}
	if strings.HasPrefix(name, tempPrefix) {
		return fmt.Errorf("the plan name %q starts with %s, which the store uses for a plan being written; choose another", name, tempPrefix)
	}
	if name[0] == '.' {
		return fmt.Errorf("the plan name %q starts with a dot; start it with a letter or a digit", name)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return fmt.Errorf("the plan name %q has %q; use only lowercase letters, digits, '.', '-' and '_'", name, r)
		}
	}
	if len(name) >= len(prevSuffix) && name[len(name)-len(prevSuffix):] == prevSuffix {
		return fmt.Errorf("the plan name %q ends in %s, which the store uses for the version before; choose another", name, prevSuffix)
	}
	return nil
}

// prevSuffix names the version kept before the last put.
const prevSuffix = ".prev"
