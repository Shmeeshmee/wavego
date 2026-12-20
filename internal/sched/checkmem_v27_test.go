package sched

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestCheckMemReachesSessions: a plan's "# check-mem: 6G" is WAVEGO_CHECK_MEM in the environment of its
// package and integration sessions; a plan without the header adds nothing (SPEC v2.7 §1 C3).
func TestCheckMemReachesSessions(t *testing.T) {
	for _, header := range []string{"# check-mem: 6G\n", ""} {
		w := newWorld(t, "1.1")
		path := filepath.Join(w.root, planDir, "RUN.tsv")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, header+string(b))
		if err := w.wait(w.start(w.opts())); err != nil {
			t.Fatalf("run: %v\n%s", err, w.out.String())
		}
		kinds := map[string]bool{}
		for _, s := range w.launc.specs {
			kinds[string(s.Kind)] = true
			n := 0
			for _, kv := range s.Env {
				if strings.HasPrefix(kv, "WAVEGO_CHECK_MEM=") {
					n++
				}
			}
			if header != "" && (envOf(s, "WAVEGO_CHECK_MEM") != "6G" || n != 1) {
				t.Errorf("%s %s: env %q", s.Kind, pkgOf(s), s.Env)
			}
			if header == "" && n != 0 {
				t.Errorf("no header: %s %s: env %q", s.Kind, pkgOf(s), s.Env)
			}
		}
		if !kinds[string(core.KindPackage)] || !kinds[string(core.KindIntegration)] {
			t.Errorf("sessions %v", kinds)
		}
	}
}
