package plan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestServicesColumnAndHeadersAnyOrder(t *testing.T) {
	for _, hdr := range []string{
		"# package\ttitle\tservices\thold",
		"# package\tservices\thold\ttitle",
		"# package\thold\ttitle\tservices",
	} {
		cols := strings.Split(strings.TrimPrefix(hdr, "# "), "\t")
		row := func(vals map[string]string) string {
			var f []string
			for _, c := range cols {
				f = append(f, vals[c])
			}
			return strings.Join(f, "\t")
		}
		tsv := "# prefix: x1\n# services: db\n# integrate-services: all\n" + hdr + "\n" +
			row(map[string]string{"package": "1.1", "title": "One", "services": "none"}) + "\n" +
			row(map[string]string{"package": "1.2", "title": "Two", "services": "ALL"}) + "\n" +
			row(map[string]string{"package": "1.3", "title": "Three", "services": "redis, db,redis"}) + "\n" +
			row(map[string]string{"package": "1.4", "title": "Four", "services": "-"}) + "\n" +
			row(map[string]string{"package": "1.5", "title": "Five", "services": ""}) + "\n"
		p := mustParse(t, tsv)
		if !reflect.DeepEqual(p.Services, []string{"db"}) || !reflect.DeepEqual(p.IntegrateServices, []string{"all"}) {
			t.Fatalf("%q: headers %v %v", hdr, p.Services, p.IntegrateServices)
		}
		want := map[core.PackageID][]string{"1.1": {"none"}, "1.2": {"all"}, "1.3": {"redis", "db"}, "1.4": nil, "1.5": nil}
		for _, pk := range p.Packages {
			if !reflect.DeepEqual(pk.Services, want[pk.ID]) {
				t.Errorf("%q: %s services %v, want %v", hdr, pk.ID, pk.Services, want[pk.ID])
			}
		}
	}
}

func TestOldPlanLeavesServicesUnset(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# package\ttitle\n1.1\tOne\n")
	if p.Services != nil || p.IntegrateServices != nil || p.Packages[0].Services != nil {
		t.Fatalf("old plan: %v %v %v", p.Services, p.IntegrateServices, p.Packages[0].Services)
	}
	if s, set := p.ServicesFor("1.1"); set || s != nil {
		t.Fatalf("ServicesFor = %v %v, want unset", s, set)
	}
	if s, set := IntegrationServices(p); set || s != nil {
		t.Fatalf("IntegrationServices = %v %v, want unset", s, set)
	}
}

func TestColumnWithoutHeaderDefaultsToNone(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# package\tservices\n1.1\t-\n1.2\tdb\n")
	if !reflect.DeepEqual(p.Services, []string{"none"}) {
		t.Fatalf("plan default %v, want [none]", p.Services)
	}
	if s, set := p.ServicesFor("1.1"); !set || !reflect.DeepEqual(s, []string{"none"}) {
		t.Fatalf("1.1: %v %v", s, set)
	}
	// An empty header still says the plan uses the setting.
	p = mustParse(t, "# prefix: x1\n# services:\n1.1\n")
	if !reflect.DeepEqual(p.Services, []string{"none"}) {
		t.Fatalf("empty header: %v", p.Services)
	}
}

func TestResolvePerPackage(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# services: db\n# package\tservices\n1.1\tnone\n1.2\tall\n1.3\tredis,db\n1.4\t-\n")
	cases := map[core.PackageID]struct {
		svc   []string
		class string
	}{
		"1.1": {[]string{"none"}, "bare"},
		"1.2": {[]string{"all"}, "stack"},
		"1.3": {[]string{"redis", "db"}, "svc:db,redis"},
		"1.4": {[]string{"db"}, "svc:db"},
	}
	for id, c := range cases {
		s, set := p.ServicesFor(id)
		if !set || !reflect.DeepEqual(s, c.svc) {
			t.Errorf("%s: %v %v, want %v", id, s, set, c.svc)
		}
		if got := core.ServiceClass(s, set); got != c.class {
			t.Errorf("%s: class %q, want %q", id, got, c.class)
		}
	}
	if s, set := IntegrationServices(p); !set || !reflect.DeepEqual(s, []string{"db"}) {
		t.Errorf("integration defaults to the plan's: %v %v", s, set)
	}
	p.IntegrateServices = []string{"all"}
	if s, _ := IntegrationServices(p); !reflect.DeepEqual(s, []string{"all"}) {
		t.Errorf("integrate-services: %v", s)
	}
}

func TestCheckServicesNamesTheLine(t *testing.T) {
	root, dir := writePlan(t, "# prefix: x1\n# services: db\n# package\tservices\n1.1\tnone\n1.2\tdb,cache\n")
	p, err := Load(RepoDir(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	err = CheckServices(root, p, []string{"db", "web"}, nil)
	if err == nil || !strings.Contains(err.Error(), "RUN.tsv line 5") || !strings.Contains(err.Error(), `"cache"`) ||
		!strings.Contains(err.Error(), "package 1.2") {
		t.Fatalf("err = %v", err)
	}
	if err := CheckServices(root, p, []string{"db", "web"}, []core.PackageID{"1.1"}); err != nil {
		t.Fatalf("only 1.1: %v", err)
	}
	if err := CheckServices(root, p, nil, nil); err != nil {
		t.Fatalf("no compose file: %v", err)
	}
	if err := CheckServices(root, p, []string{"web"}, []core.PackageID{"1.1"}); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("header: %v", err)
	}
}
