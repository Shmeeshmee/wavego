package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/shot"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestPicturePage: the page of a picture answers on loopback with every id wave_look asks for, refuses writes
// even with its token, does not mark a run read, and is gone once stopped; the tool's answer has neither its
// address nor its token.
func TestPicturePage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	ids := storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var base, token string
	get := func(path string) string {
		t.Helper()
		r, err := http.Get(strings.TrimSuffix(base, "/") + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", path, r.StatusCode)
		}
		return string(b)
	}
	d := mcp.Deps{Store: st, AllowRepos: []string{storetest.RepoB}, Version: "test",
		Page: func(ctx context.Context) (string, func(), error) { return picturePage(ctx, st, "wavego") },
		Shoot: func(_ context.Context, b string, p shot.Page) ([]byte, error) {
			base = b
			page := get(p.Path)
			for _, id := range append([]string{p.Selector}, p.Leave...) {
				if id != "" && !strings.Contains(page, `id="`+id+`"`) {
					t.Errorf("%s has no element %s", p.Path, id)
				}
			}
			m := regexp.MustCompile(`<meta name="[a-z-]*token[a-z-]*" content="([0-9a-f]{64})"`).FindStringSubmatch(page)
			if m == nil {
				t.Fatal("no token in the page")
			}
			token = m[1]
			req, _ := http.NewRequest("POST", base+"api/runs/"+ids[3]+"/stop", strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Wavego-Token", token)
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			r.Body.Close()
			if r.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("a write answered %d", r.StatusCode)
			}
			return []byte("jpeg"), nil
		}}
	for _, args := range []string{`{"page":"overview"}`, `{"page":"run","id":"` + ids[2] + `"}`, `{"page":"timeline","id":"` + ids[2] + `"}`} {
		var out strings.Builder
		line := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wave_look","arguments":` + args + `}}`
		if err := mcp.Serve(context.Background(), d, strings.NewReader(line), &out); err != nil {
			t.Fatal(err)
		}
		var a struct{ Result struct{ IsError bool } }
		if err := json.Unmarshal([]byte(out.String()), &a); err != nil || a.Result.IsError || !strings.Contains(out.String(), `"image/jpeg"`) {
			t.Fatalf("%s: %v %s", args, err, out.String())
		}
		if token == "" || strings.Contains(out.String(), token) || strings.Contains(out.String(), "127.0.0.1") {
			t.Errorf("%s: the address or the token is in the answer: %s", args, out.String())
		}
		if r, err := http.Get(base); err == nil {
			r.Body.Close()
			t.Error("the page still answers")
		}
	}
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.ID == ids[2] && r.Read {
			t.Error("the picture marked the run read")
		}
	}
}

func TestDoctorPictures(t *testing.T) {
	env, _ := okEnv(t)
	if l := lineOf(t, doctor(env), "pictures"); l.Level != levelOK || !strings.Contains(l.Text, "/usr/bin/google-chrome") {
		t.Errorf("%+v", l)
	}
	env.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
	if l := lineOf(t, doctor(env), "pictures"); l.Level != levelWarning || !strings.Contains(l.Text, "Chromium") {
		t.Errorf("%+v", l)
	}
}
