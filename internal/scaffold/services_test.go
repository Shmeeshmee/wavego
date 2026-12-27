package scaffold_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	. "github.com/Shmeeshmee/wavego/internal/scaffold"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

type composeText string

func (c composeText) ComposeConfig(string) ([]byte, error) {
	if c == "" {
		return nil, errors.New("no configuration file provided")
	}
	return []byte(c), nil
}

const composeJSON = `{"services":{
 "db":{"image":"registry.example.com:5000/postgis/postgis:16@sha256:ab","environment":{"POSTGRES_PASSWORD":"s3cret"},"ports":[{"target":5432,"protocol":"tcp","published":"5432"}]},
 "queue-1":{"image":"redis","ports":[{"target":6379},{"target":6379,"protocol":"udp"},{"target":8001}]},
 "metrics":{"image":"example/redis-exporter:1","ports":[{"target":9121}]},
 "hidden":{"image":"mysql:8"},
 "near":{"image":"mongo:7","network_mode":"host","ports":[{"target":27017}]},
 "web":{"ports":[{"target":80}]}}}`

func TestFindShareable(t *testing.T) {
	got, err := FindShareable([]byte(composeJSON))
	want := []Shareable{{Name: "db", Database: true, Ports: []int{5432}}, {Name: "queue-1", Ports: []int{6379, 8001}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v %v", got, err)
	}
	if _, err := FindShareable([]byte("x")); err == nil {
		t.Error("no error for text that is no JSON")
	}
}

func TestWriteServicesParses(t *testing.T) {
	root := t.TempDir()
	path, found, err := WriteServices(root, composeText(composeJSON))
	if err != nil || len(found) != 2 || path != filepath.Join(root, ".wavego", "services.conf") {
		t.Fatalf("%s %+v %v", path, found, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	known := []string{"db", "queue-1", "web"}
	f, err := shared.Parse(data, known)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !reflect.DeepEqual(f.Shared, []string{"db", "queue-1"}) || f.Create != ServicesScript+" create {name}" ||
		f.Drop != ServicesScript+" drop {name}" || f.Prepare != "" {
		t.Errorf("file %+v", f)
	}
	env, err := f.Vars("wgo_x_1_1", func(_ string, port int) (int, error) { return port + 1, nil })
	want := []string{"DB_ADDR=127.0.0.1:5433", "QUEUE_1_ADDR=127.0.0.1:6380", "QUEUE_1_ADDR_8001=127.0.0.1:8002", "TEST_NAME=wgo_x_1_1"}
	if err != nil || !reflect.DeepEqual(env, want) {
		t.Errorf("env %q %v", env, err)
	}
	if strings.Contains(string(data), "s3cret") {
		t.Error("a value of the compose file is in the committed file")
	}
	// The examples parse too once they are switched on.
	f, err = shared.Parse([]byte(strings.ReplaceAll(string(data), "\n## ", "\n# ")), known)
	if err != nil || len(f.Env) != 5 || f.Prepare == "" {
		t.Errorf("examples: %+v %v", f, err)
	}

	// Never overwritten.
	if err := os.WriteFile(path, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := WriteServices(root, composeText(composeJSON)); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second write: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "# mine\n" {
		t.Errorf("overwritten: %s", data)
	}
}

// Caches alone need nothing made: the commands stay switched off.
func TestWriteServicesCacheAlone(t *testing.T) {
	path, _, err := WriteServices(t.TempDir(), composeText(`{"services":{"9cache":{"image":"valkey/valkey:8","ports":[{"target":6379}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	f, err := shared.Parse(data, []string{"9cache"})
	if err != nil || f.Create != "" || f.Drop != "" || f.Env[0] != "_9CACHE_ADDR=127.0.0.1:{port:9cache:6379}" {
		t.Errorf("%+v %v", f, err)
	}
}

func TestWriteServicesWithoutOne(t *testing.T) {
	for _, c := range []string{"", `{"services":{"web":{"image":"nginx","ports":[{"target":80}]}}}`} {
		root := t.TempDir()
		if _, _, err := WriteServices(root, composeText(c)); err == nil {
			t.Errorf("%q: no error", c)
		}
		if _, err := os.Stat(filepath.Join(root, ".wavego")); err == nil {
			t.Errorf("%q: a folder was made", c)
		}
	}
}
