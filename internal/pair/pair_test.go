package pair

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

func newStore(t *testing.T) (*Store, *clock) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := &clock{t: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
	return &Store{Path: filepath.Join(os.Getenv("WAVEGO_HOME"), "devices.json"), Now: c.now}, c
}

func mustCode(t *testing.T, s *Store) string {
	t.Helper()
	code, _, err := s.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestCodeIsRandomAndExpiresInTenMinutes(t *testing.T) {
	s, c := newStore(t)
	a, exp, err := s.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(c.t.Add(10 * time.Minute)) {
		t.Errorf("expires %v, want ten minutes on", exp)
	}
	if len(a) != 43 {
		t.Errorf("code %q is not 32 bytes in base64url", a)
	}
	if b := mustCode(t, s); a == b {
		t.Error("two codes are the same")
	}
}

func TestCodeUsedTwiceIsRefused(t *testing.T) {
	s, _ := newStore(t)
	code := mustCode(t, s)
	tok, err := s.Pair(code, "phone", "10.0.0.2")
	if err != nil || len(tok) != 43 {
		t.Fatalf("first pair: %q %v", tok, err)
	}
	if _, err := s.Pair(code, "other", "10.0.0.3"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("second pair: %v, want ErrBadCode", err)
	}
	ds, _ := s.Devices()
	if len(ds) != 1 || ds[0].Name != "phone" {
		t.Fatalf("devices %+v", ds)
	}
}

func TestExpiredCodeIsRefused(t *testing.T) {
	s, c := newStore(t)
	code := mustCode(t, s)
	c.add(10 * time.Minute)
	if _, err := s.Pair(code, "phone", "10.0.0.2"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("expired: %v, want ErrBadCode", err)
	}
	code = mustCode(t, s)
	c.add(9*time.Minute + 59*time.Second)
	if _, err := s.Pair(code, "phone", "10.0.0.2"); err != nil {
		t.Fatalf("just in time: %v", err)
	}
}

func TestUnknownAndEmptyCodesAreRefused(t *testing.T) {
	s, _ := newStore(t)
	mustCode(t, s)
	for _, code := range []string{"", "nope"} {
		if _, err := s.Pair(code, "phone", "10.0.0.2"); !errors.Is(err, ErrBadCode) {
			t.Errorf("code %q: %v", code, err)
		}
	}
}

func TestOnlyHashesAreStoredAndModeIs0600(t *testing.T) {
	s, _ := newStore(t)
	code := mustCode(t, s)
	other := mustCode(t, s)
	tok, err := s.Pair(code, "phone", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{tok, code, other} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the file holds a secret in clear: %s", b)
		}
	}
	if !strings.Contains(string(b), hash(tok)) || !strings.Contains(string(b), hash(other)) {
		t.Errorf("the file lacks the hashes: %s", b)
	}
	for _, p := range []string{s.Path, s.Path + ".lock"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", filepath.Base(p), fi.Mode().Perm())
		}
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(s.Path), ".devices-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestCheckUpdatesLastSeen(t *testing.T) {
	s, c := newStore(t)
	paired := c.t
	tok, err := s.Pair(mustCode(t, s), "phone", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	c.add(5 * time.Minute)
	d, ok := s.Check(tok, "10.0.0.2")
	if !ok || d.Name != "phone" || !d.Paired.Equal(paired) || !d.LastSeen.Equal(c.t) {
		t.Fatalf("check: %+v %v", d, ok)
	}
	ds, _ := s.Devices()
	if !ds[0].LastSeen.Equal(c.t) {
		t.Fatalf("last seen not kept: %+v", ds)
	}
	if _, ok := s.Check(tok+"x", "10.0.0.2"); ok {
		t.Fatal("a wrong token passed")
	}
	if _, ok := s.Check("", "10.0.0.2"); ok {
		t.Fatal("an empty token passed")
	}
}

func TestRemoveEndsDevice(t *testing.T) {
	s, _ := newStore(t)
	tok, _ := s.Pair(mustCode(t, s), "phone", "10.0.0.2")
	tok2, _ := s.Pair(mustCode(t, s), "phone", "10.0.0.3")
	ds, _ := s.Devices()
	if len(ds) != 2 || ds[0].Name != "phone 2" && ds[1].Name != "phone 2" {
		t.Fatalf("a taken name was not numbered: %+v", ds)
	}
	if err := s.Remove("phone"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Check(tok, "10.0.0.2"); ok {
		t.Fatal("a removed device passed")
	}
	if _, ok := s.Check(tok2, "10.0.0.3"); !ok {
		t.Fatal("the other device was ended too")
	}
	if err := s.Remove("phone"); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("remove twice: %v", err)
	}
}

func TestRateLimit(t *testing.T) {
	s, c := newStore(t)
	from := "203.0.113.9"
	for i := 0; i < 9; i++ {
		s.Check("bad", from)
		c.add(time.Second)
	}
	if s.Limited(from) {
		t.Fatal("limited after nine failures")
	}
	code := mustCode(t, s)
	if _, err := s.Pair("bad", "x", from); !errors.Is(err, ErrBadCode) {
		t.Fatal(err)
	}
	if !s.Limited(from) {
		t.Fatal("not limited after ten failures in a minute")
	}
	if s.Limited("203.0.113.10") {
		t.Fatal("another address is limited")
	}
	if _, err := s.Pair(code, "x", from); !errors.Is(err, ErrLimited) {
		t.Fatalf("pair while limited: %v", err)
	}
	c.add(10*time.Minute - time.Second)
	if !s.Limited(from) {
		t.Fatal("the limit ended before ten minutes")
	}
	c.add(time.Second)
	if s.Limited(from) {
		t.Fatal("still limited after ten minutes")
	}
	if _, err := s.Pair(mustCode(t, s), "x", from); err != nil {
		t.Fatalf("pair after the limit: %v", err)
	}
}

func TestFailuresOlderThanAMinuteDoNotCount(t *testing.T) {
	s, c := newStore(t)
	from := "203.0.113.9"
	for i := 0; i < 20; i++ {
		s.Check("bad", from)
		c.add(7 * time.Second) // nine in any minute
	}
	if s.Limited(from) {
		t.Fatal("limited though no minute held ten failures")
	}
}

func TestLimitedRefusesAValidToken(t *testing.T) {
	s, _ := newStore(t)
	tok, _ := s.Pair(mustCode(t, s), "phone", "10.0.0.2")
	for i := 0; i < 10; i++ {
		s.Check("bad", "10.0.0.2")
	}
	if _, ok := s.Check(tok, "10.0.0.2"); ok {
		t.Fatal("a limited address passed")
	}
}

func TestTwoWritersAtOnceAreBothKept(t *testing.T) {
	s, _ := newStore(t)
	const n = 16
	codes := make([]string, n)
	for i := range codes {
		codes[i] = mustCode(t, s)
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// a Store of its own, as another process would have
			other := &Store{Path: s.Path, Now: s.Now}
			if _, err := other.Pair(codes[i], "phone", "10.0.0.2"); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	ds, err := s.Devices()
	if err != nil || len(ds) != n {
		t.Fatalf("kept %d devices of %d: %v", len(ds), n, err)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"":                      "device",
		"  iPhone \n":           "iPhone",
		"a\x00b":                "a b",
		strings.Repeat("x", 99): strings.Repeat("x", 64),
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSaveFailureKeepsTheFile(t *testing.T) {
	s, _ := newStore(t)
	tok, _ := s.Pair(mustCode(t, s), "phone", "10.0.0.2")
	rename = func(string, string) error { return errors.New("stopped") }
	defer func() { rename = os.Rename }()
	if err := s.Remove("phone"); err == nil {
		t.Fatal("remove did not report the failed save")
	}
	rename = os.Rename
	if _, ok := s.Check(tok, "10.0.0.2"); !ok {
		t.Fatal("the device was lost by a failed save")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(s.Path), ".devices-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}
