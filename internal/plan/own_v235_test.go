package plan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestOwnServices(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# services: db\n# integrate-services: own:db\n# package\tservices\n"+
		"1.1\town:db\n1.2\tcache,OWN:db,own:db\n1.3\tall own:db\n1.4\tnone own:db\n1.5\t-\n")
	if !reflect.DeepEqual(p.IntegrateServices, []string{"own:db"}) {
		t.Errorf("integrate-services %q", p.IntegrateServices)
	}
	for id, c := range map[core.PackageID]struct {
		services []string
		class    string
	}{
		"1.1": {[]string{"own:db"}, "svc:db"},
		"1.2": {[]string{"cache", "own:db"}, "svc:cache,db"},
		"1.3": {[]string{"all", "own:db"}, core.ClassStack},
		"1.4": {[]string{"none"}, core.ClassBare},
		"1.5": {[]string{"db"}, "svc:db"},
	} {
		s, set := p.ServicesFor(id)
		if !set || !reflect.DeepEqual(s, c.services) {
			t.Errorf("%s: %q, want %q", id, s, c.services)
		}
		if got := core.ServiceClass(s, set); got != c.class {
			t.Errorf("%s: class %q, want %q", id, got, c.class)
		}
	}
}

func TestOwnWithoutAService(t *testing.T) {
	for tsv, want := range map[string]string{
		"# prefix: x1\n# package\tservices\n1.1\town: db\n": "line 3: services column",
		"# prefix: x1\n# services: own:all\n1.1\n":          "line 2: services:",
		"# prefix: x1\n# integrate-services: own:none\n":    "line 2: integrate-services:",
	} {
		if _, err := Parse([]byte(tsv)); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "own:") {
			t.Errorf("%q: %v, want %q", tsv, err, want)
		}
	}
}

func TestCheckServicesOwn(t *testing.T) {
	root, dir := writePlan(t, "# prefix: x1\n# package\tservices\n1.1\town:db\n1.2\town:cache\n")
	p, err := Load(RepoDir(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckServices(root, p, []string{"cache", "db"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckServices(root, p, []string{"db"}, nil); err == nil || !strings.Contains(err.Error(), "line 4") ||
		!strings.Contains(err.Error(), `the service "cache"`) {
		t.Fatalf("err = %v", err)
	}
}
