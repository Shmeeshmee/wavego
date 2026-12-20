// Package pair keeps the pairing codes and the paired devices of the remote listener (v2.19): a code made on
// the computer is used once by a phone, which gets a device token in a cookie. Everything lives in one file,
// <WAVEGO_HOME>/devices.json (mode 0600), read and written only while holding an flock on <file>.lock, and
// replaced atomically. The file keeps only SHA-256 hashes of the codes and the tokens.
package pair

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const (
	// CodeTTL is how long a pairing code stays valid.
	CodeTTL = 10 * time.Minute
	// failWindow, failLimit and blockFor are P2's rate limit: failLimit failures from one address within
	// failWindow refuse that address for blockFor.
	failWindow = time.Minute
	failLimit  = 10
	blockFor   = 10 * time.Minute
	// seenEvery is how often Check writes a device's last seen: a page load fetches several addresses, and
	// one write a minute is enough for a "last seen" column.
	seenEvery = time.Minute
	// maxName is the longest device name kept, in runes.
	maxName = 64
)

var (
	// ErrBadCode is returned by Pair for a code that is unknown, used or expired.
	ErrBadCode = errors.New("pair: the pairing code is not valid")
	// ErrLimited is returned by Pair for an address under the rate limit.
	ErrLimited = errors.New("pair: too many failed attempts, try again later")
	// ErrNoDevice is returned by Remove for a name no paired device has.
	ErrNoDevice = errors.New("pair: no paired device has that name")
)

// rename is os.Rename; a test replaces it.
var rename = os.Rename

// Store is the devices file. Path is <WAVEGO_HOME>/devices.json; Now is time.Now when nil.
type Store struct {
	Path string
	Now  func() time.Time
}

// Device is a paired device as the Settings page and `wavego pair --list` show it.
type Device struct {
	Name     string
	Paired   time.Time
	LastSeen time.Time
}

type deviceJSON struct {
	Name     string    `json:"name"`
	Hash     string    `json:"token_sha256"`
	Paired   time.Time `json:"paired"`
	LastSeen time.Time `json:"last_seen"`
}

type codeJSON struct {
	Hash    string    `json:"code_sha256"`
	Expires time.Time `json:"expires"`
}

type failJSON struct {
	Times []time.Time `json:"times,omitempty"`
	Until time.Time   `json:"until,omitempty"`
}

type fileJSON struct {
	Devices  []deviceJSON         `json:"devices"`
	Codes    []codeJSON           `json:"codes,omitempty"`
	Failures map[string]*failJSON `json:"failures,omitempty"`
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// NewCode makes a pairing code: 32 random bytes, base64url without padding, valid for CodeTTL.
func (s *Store) NewCode() (string, time.Time, error) {
	code, err := random()
	if err != nil {
		return "", time.Time{}, err
	}
	var expires time.Time
	err = s.update(func(f *fileJSON, now time.Time) (bool, error) {
		expires = now.Add(CodeTTL)
		f.Codes = append(f.Codes, codeJSON{Hash: hash(code), Expires: expires})
		return true, nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// Pair spends a pairing code and pairs a device named name, returning its token. A code is used once; an
// unknown, used or expired code gives ErrBadCode and counts as a failure from the address from; an address
// under the rate limit gets ErrLimited. A name already taken gets a number after it.
func (s *Store) Pair(code, name, from string) (string, error) {
	token, err := random()
	if err != nil {
		return "", err
	}
	var result error
	err = s.update(func(f *fileJSON, now time.Time) (bool, error) {
		if limited(f, from, now) {
			result = ErrLimited
			return false, nil
		}
		h := hash(code)
		for i, c := range f.Codes {
			if code != "" && equal(c.Hash, h) {
				f.Codes = append(f.Codes[:i:i], f.Codes[i+1:]...)
				if !now.Before(c.Expires) {
					fail(f, from, now)
					result = ErrBadCode
					return true, nil
				}
				f.Devices = append(f.Devices, deviceJSON{
					Name: uniqueName(f, cleanName(name)), Hash: hash(token), Paired: now, LastSeen: now,
				})
				return true, nil
			}
		}
		fail(f, from, now)
		result = ErrBadCode
		return true, nil
	})
	if err != nil {
		return "", err
	}
	if result != nil {
		return "", result
	}
	return token, nil
}

// Check finds the device of a token and updates its last seen. A token that matches no device counts as a
// failure from the address from; an empty token (no cookie) does not. An address under the rate limit is
// refused whatever its token.
func (s *Store) Check(token, from string) (Device, bool) {
	var d Device
	var ok bool
	err := s.update(func(f *fileJSON, now time.Time) (bool, error) {
		if limited(f, from, now) {
			return false, nil
		}
		if token == "" {
			return false, nil
		}
		h := hash(token)
		for i := range f.Devices {
			dev := &f.Devices[i]
			if equal(dev.Hash, h) {
				ok = true
				changed := now.Sub(dev.LastSeen) >= seenEvery
				if changed {
					dev.LastSeen = now
				}
				d = Device{Name: dev.Name, Paired: dev.Paired, LastSeen: dev.LastSeen}
				return changed, nil
			}
		}
		fail(f, from, now)
		return true, nil
	})
	if err != nil {
		return Device{}, false
	}
	return d, ok
}

// Devices lists the paired devices, the most recently paired first.
func (s *Store) Devices() ([]Device, error) {
	var out []Device
	err := s.update(func(f *fileJSON, _ time.Time) (bool, error) {
		for _, d := range f.Devices {
			out = append(out, Device{Name: d.Name, Paired: d.Paired, LastSeen: d.LastSeen})
		}
		return false, nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Paired.After(out[j].Paired) })
	return out, err
}

// Remove ends the device named name at once: its token no longer passes Check. A name no device has gives
// ErrNoDevice.
func (s *Store) Remove(name string) error {
	found := false
	err := s.update(func(f *fileJSON, _ time.Time) (bool, error) {
		kept := f.Devices[:0]
		for _, d := range f.Devices {
			if d.Name == name {
				found = true
				continue
			}
			kept = append(kept, d)
		}
		f.Devices = kept
		return found, nil
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: %q", ErrNoDevice, name)
	}
	return nil
}

// Limited reports whether the address from is under P2's rate limit: ten failed pairing or cookie checks
// within a minute refuse it for the next ten minutes.
func (s *Store) Limited(from string) bool {
	var l bool
	err := s.update(func(f *fileJSON, now time.Time) (bool, error) {
		l = limited(f, from, now)
		return false, nil
	})
	return err == nil && l
}

func limited(f *fileJSON, from string, now time.Time) bool {
	r := f.Failures[from]
	return r != nil && now.Before(r.Until)
}

// fail counts a failure from an address and starts its block at the tenth within failWindow.
func fail(f *fileJSON, from string, now time.Time) {
	if f.Failures == nil {
		f.Failures = map[string]*failJSON{}
	}
	r := f.Failures[from]
	if r == nil {
		r = &failJSON{}
		f.Failures[from] = r
	}
	r.Times = append(recent(r.Times, now), now)
	if len(r.Times) >= failLimit {
		r.Until = now.Add(blockFor)
		r.Times = nil
	}
}

func recent(times []time.Time, now time.Time) []time.Time {
	var out []time.Time
	for _, t := range times {
		if now.Sub(t) < failWindow {
			out = append(out, t)
		}
	}
	return out
}

// prune drops expired codes and failure records that no longer matter, so the file does not grow.
func prune(f *fileJSON, now time.Time) {
	codes := f.Codes[:0]
	for _, c := range f.Codes {
		if now.Before(c.Expires) {
			codes = append(codes, c)
		}
	}
	f.Codes = codes
	for from, r := range f.Failures {
		r.Times = recent(r.Times, now)
		if len(r.Times) == 0 && !now.Before(r.Until) {
			delete(f.Failures, from)
		}
	}
}

// update reads the file under its lock, calls fn, and writes the file back when fn says it changed.
func (s *Store) update(fn func(f *fileJSON, now time.Time) (bool, error)) error {
	if s.Path == "" {
		return errors.New("pair: the store has no path")
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("pair: create %s: %w", dir, err)
	}
	lock, err := os.OpenFile(s.Path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("pair: open the lock: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("pair: lock %s: %w", s.Path, err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) //nolint:errcheck

	var f fileJSON
	b, err := os.ReadFile(s.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("pair: read %s: %w", s.Path, err)
	default:
		if err := json.Unmarshal(b, &f); err != nil {
			return fmt.Errorf("pair: read %s: %w", s.Path, err)
		}
	}
	now := s.now()
	changed, err := fn(&f, now)
	if err != nil || !changed {
		return err
	}
	prune(&f, now)
	return s.write(&f)
}

func (s *Store) write(f *fileJSON) error {
	if f.Devices == nil {
		f.Devices = []deviceJSON{}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("pair: save: %w", err)
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), ".devices-*.tmp")
	if err != nil {
		return fmt.Errorf("pair: save: %w", err)
	}
	name := tmp.Name()
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.Write(b)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = rename(name, s.Path)
	}
	if err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("pair: save %s: %w", s.Path, err)
	}
	return nil
}

func random() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("pair: random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// cleanName keeps a device name printable and short; an empty one becomes "device".
func cleanName(name string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(name) {
		if n == maxName {
			break
		}
		if !unicode.IsPrint(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "device"
	}
	return out
}

// uniqueName adds " 2", " 3", ... to a name another device already has, so Remove by name ends one device.
func uniqueName(f *fileJSON, name string) string {
	taken := map[string]bool{}
	for _, d := range f.Devices {
		taken[d.Name] = true
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		n := name + " " + strconv.Itoa(i)
		if !taken[n] {
			return n
		}
	}
}
