package e2e

// The end-to-end scenarios of the v2.35 SPEC, with the real binary and the stand-in Docker: five packages work at once
// in five databases of one server (H1 to H5), a package with own:db has a server of its own, and a killed supervisor's
// server is replaced by the resume (H4). In each, the main checkout's own stack, on the port of the compose file, and
// a stack of another repository run beside the run and are the same after it (H2).

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/e2e/fakedocker"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

const sharedCompose = `services:
  db:
    image: db:1
    ports:
      - "127.0.0.1:${DB_PORT:-5432}:5432"
    volumes:
      - data:/data
volumes:
  data:
`

const sharedConf = `# What the packages of a run share.
# shared: db
# env: DATABASE_URL=db://app@127.0.0.1:{port:db:5432}/{name}
# create: sh scripts/db.sh create {name}
# drop: sh scripts/db.sh drop {name}
# prepare: sh scripts/db.sh template
`

// sharedDB is the repository's scripts/db.sh: a database is a folder in the data of the container that has the port of
// DATABASE_URL. create copies what template made and fails for a database that is there; run <script> runs in the
// database of DATABASE_URL. Each call but run is a line of db.log.
const sharedDB = `set -eu
port=${DATABASE_URL##*:}
port=${port%%/*}
c=$(docker ps -q --filter "publish=$port")
[ -n "$c" ] || { echo "connection refused: port $port"; exit 1; }
[ "$1" = run ] || echo "$*" >>"$FAKEDOCKER_DIR/db.log"
exec docker exec "$c" sh -euc 'cd "$FAKEDOCKER_DATA"
case $1 in
template) mkdir template; echo migrated >template/schema ;;
create) mkdir "$2"; cp template/schema "$2/" ;;
drop) rm -r "$2" ;;
run) cd "$3"; eval "$2" ;;
esac' sh "$1" "${2-}" "${DATABASE_URL##*/}"
`

// sharedHarness is stacksHarness for a plan of these batches in a repository that shares db. services is the services
// column of the packages that have one.
func sharedHarness(t *testing.T, batches [][]string, header string, services map[string]string) (*Harness, *Stacks) {
	t.Helper()
	h, d := stacksHarness(t, batches[0], "", "max = 1\n")
	h.EditConfig("max_sessions = 4\n", "max_sessions = 8\n")
	h.write(filepath.Join(h.Repo, "compose.yaml"), sharedCompose)
	h.write(filepath.Join(h.Repo, filepath.FromSlash(shared.Path)), sharedConf)
	h.write(filepath.Join(h.Repo, "scripts", "db.sh"), sharedDB)
	files := planFiles(batches)
	tsv := strings.Replace(header+files["RUN.tsv"], "\thold\n", "\thold\tservices\n", 1)
	for p, s := range services {
		tsv = strings.Replace(tsv, "\tPackage "+p+"\t\n", "\tPackage "+p+"\t\t"+s+"\n", 1)
	}
	files["RUN.tsv"] = tsv
	for name, text := range files {
		h.write(filepath.Join(h.Repo, Plan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: shared services")
	return h, d
}

// sharedCheck is the check that runs script in the package's database.
func sharedCheck(script string) string {
	return "wavego check --services db -- sh scripts/db.sh run '" + script + "'"
}

// sharedOthers starts the main checkout's stack and one of another repository, each with a row, and returns the check
// that both are as they were and that nothing else is left.
func sharedOthers(t *testing.T, h *Harness, d *Stacks) (check func()) {
	t.Helper()
	docker := func(dir string, args ...string) string {
		t.Helper()
		out, code := h.exec(dir, filepath.Join(filepath.Dir(h.Wavego), "stacks", "docker"), nil, args...)
		if code != 0 {
			t.Fatalf("docker %s: exit %d: %s", strings.Join(args, " "), code, h.Stderr)
		}
		return out
	}
	other := filepath.Join(h.Root, "example-app")
	h.write(filepath.Join(other, "compose.yaml"), strings.Replace(sharedCompose, ":-5432}", ":-5431}", 1))
	names := []string{"repo-db-1", "example-app-db-1"}
	for i, dir := range []string{h.Repo, other} {
		docker(dir, "compose", "up", "-d", "--wait")
		docker(dir, "exec", names[i], "sh", "-c", "echo owner >$FAKEDOCKER_DATA/row")
	}
	was := d.State()
	return func() {
		t.Helper()
		now := d.State()
		if !reflect.DeepEqual(now.Containers, was.Containers) {
			t.Errorf("containers after the run:\n%+v\nwant those from before it:\n%+v", now.Containers, was.Containers)
		}
		if !reflect.DeepEqual(now.Resources, was.Resources) {
			t.Errorf("networks and volumes after the run:\n%+v\nwant those from before it:\n%+v", now.Resources, was.Resources)
		}
		for _, n := range names {
			if out := docker(h.Repo, "exec", n, "sh", "-c", "ls $FAKEDOCKER_DATA; cat $FAKEDOCKER_DATA/row"); out != "row\nowner\n" {
				t.Errorf("the data of %s after the run: %q", n, out)
			}
		}
	}
}

// assertSharedDone checks that the run finished with every package done and without a container lease.
func assertSharedDone(t *testing.T, h *Harness, d *Stacks, batches [][]string) {
	t.Helper()
	st, _ := state(t, h)
	if st.Status != core.RunFinished {
		t.Errorf("run %s (%s), want finished", st.Status, st.Reason)
	}
	for _, p := range slices.Concat(batches...) {
		if ps := pkgState(st, p); ps == nil || ps.Status != core.PkgDone {
			t.Errorf("%s: %+v, want done; its script printed:\n%s", p, ps, d.Out(p))
		}
	}
	if ls := stackLeasesLeft(t, h); len(ls) != 0 {
		t.Errorf("container leases left after the run: %+v", ls)
	}
}

// sharedEventsOf is the shared events, each as its state with its package: "created 1.1".
func sharedEventsOf(t *testing.T, evs []core.Event) (all []string, data []core.SharedData) {
	t.Helper()
	for _, e := range evs {
		if e.Type != core.EvShared {
			continue
		}
		var d core.SharedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		all, data = append(all, strings.TrimSpace(d.State+" "+string(d.Package))), append(data, d)
	}
	return all, data
}

// sharedOps is what happened to the containers of a compose project, oldest first.
func sharedOps(s *fakedocker.State, project string) []string {
	var out []string
	for _, c := range s.Changes {
		if c.Project == project {
			out = append(out, c.Op)
		}
	}
	return out
}

// sharedFileText is a file that a script left in the folder of Stacks.
func sharedFileText(d *Stacks, name string) string {
	b, _ := os.ReadFile(filepath.Join(d.Dir, name))
	return strings.TrimSpace(string(b))
}

func sorted(s []string) []string { return slices.Sorted(slices.Values(s)) }

// sharedServerProject is the compose project of the run's shared services, named after the main checkout the run
// started in.
func sharedServerProject(t *testing.T, h *Harness) string {
	t.Helper()
	dir := onlyRun(t, h)
	for _, e := range readEvents(t, dir) {
		var d core.RunStartedData
		if e.Type == core.EvRunStarted && e.Decode(&d) == nil {
			return shared.ServerProject(filepath.Base(filepath.Dir(filepath.Dir(dir))), Prefix, d.Repo)
		}
	}
	t.Fatalf("run %s has not started", dir)
	return ""
}

// TestE2EV235OneServer: five packages test at the same moment, each in a database of its own, on one server, though
// containers.max has room for one stack. Each database is made once, keeps its rows for the package's next check, and
// is dropped at the package's end.
func TestE2EV235OneServer(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2", "1.3", "1.4", "1.5"}
	h, d := sharedHarness(t, [][]string{pkgs}, "# services: db\n", nil)
	keepTranscripts(h)
	others := sharedOthers(t, h, d)
	for _, p := range pkgs {
		script := `touch "$FAKEDOCKER_DIR/session.` + p + `"
await 5 session.
` + sharedCheck(`grep migrated schema; echo `+p+` >>row; echo "$DATABASE_URL" >"$FAKEDOCKER_DIR/url.`+p+`"; touch "$FAKEDOCKER_DIR/in.`+p+`"; await 5 in.`)
		if p == "1.1" {
			script += "\nwavego queue >\"$FAKEDOCKER_DIR/queue\""
		}
		d.Session(p, script+"\n"+sharedCheck(`cp row "$FAKEDOCKER_DIR/row.`+p+`"`))
	}

	mustRun(t, h, 0, "run", Plan, "--all", "--max", "5")
	assertSharedDone(t, h, d, [][]string{pkgs})
	others()

	project := sharedServerProject(t, h)
	s := d.State()
	if ops := sharedOps(s, project); !reflect.DeepEqual(ops, []string{"start", "stop", "remove"}) {
		t.Errorf("containers of %s: %q, want one server, started once and removed", project, ops)
	}
	var log []string
	urls := map[string]bool{}
	for _, p := range pkgs {
		if ops := sharedOps(s, StackProject(p)); len(ops) != 0 {
			t.Errorf("%s had a stack of its own: %q", p, ops)
		}
		name := shared.Name(Prefix, core.PackageID(p))
		log = append(log, "create "+name, "drop "+name)
		url := sharedFileText(d, "url."+p)
		if !strings.HasSuffix(url, "/"+name) || strings.Contains(url, ":5432/") {
			t.Errorf("%s: DATABASE_URL %q, want the database %s on a free port", p, url, name)
		}
		urls[strings.TrimSuffix(url, name)] = true
		if row := sharedFileText(d, "row."+p); row != p {
			t.Errorf("%s: its second check read %q, want its own row alone", p, row)
		}
		brief, err := os.ReadFile(filepath.Join(onlyRun(t, h), "packages", p, "brief.md"))
		if err != nil || !strings.Contains(string(brief), "Shared services (`db`)") {
			t.Errorf("%s: the brief does not say what is shared (%v)", p, err)
		}
	}
	if len(urls) != 1 {
		t.Errorf("the packages saw the servers %v, want one", urls)
	}
	got := strings.Split(sharedFileText(d, "db.log"), "\n")
	if got[0] != "template" || !reflect.DeepEqual(sorted(got[1:]), sorted(log)) {
		t.Errorf("the repository's commands ran as %q, want template first, then a create and a drop per package", got)
	}

	_, evs := state(t, h)
	all, data := sharedEventsOf(t, evs)
	want := []string{"up", "stopped"}
	for _, p := range pkgs {
		want = append(want, "created "+p, "dropped "+p)
	}
	// A check's events come through its package's folder, so up may be read after another package's created.
	if !reflect.DeepEqual(sorted(all), sorted(want)) || all[len(all)-1] != "stopped" {
		t.Errorf("shared events %q, want up, five created and dropped, then stopped", all)
	}
	if up := slices.Index(all, "up"); up >= 0 && data[up].Project != project {
		t.Errorf("up in project %q, want %s", data[up].Project, project)
	}
	if n := count(evs, core.EvContainers, ""); n != 0 {
		t.Errorf("%d containers events, want none: no package has a stack", n)
	}
	id := filepath.Base(onlyRun(t, h))
	if q := sharedFileText(d, "queue"); !strings.Contains(q, "shared by 5 packages of "+id) {
		t.Errorf("wavego queue during the run does not say who shares the server:\n%s", q)
	}
	if out := mustRun(t, h, 0, "report", id); !strings.Contains(out, "Databases made: 5, for 5 packages") {
		t.Errorf("the run report does not count the databases:\n%s", out)
	}
	if t.Failed() {
		t.Log(dump(t, h))
	}
}

// TestE2EV235OwnServer: 1.3 has own:db and tests on the stack of its worktree, without the variables of the shared
// server, while 1.1 and 1.2 share one; --fresh gives 1.2 a new database and leaves 1.1's alone. Once batch 1 is merged
// nobody that is left may use the server: it is removed while 2.1 works.
func TestE2EV235OwnServer(t *testing.T) {
	fullSet(t)
	t.Parallel()
	batches := [][]string{{"1.1", "1.2", "1.3"}, {"2.1"}}
	h, d := sharedHarness(t, batches, "# services: db\n# integrate-services: none\n", map[string]string{"1.3": "own:db", "2.1": "none"})
	h.EditConfig("[containers]\nmax = 1\n", "[containers]\nmax = 2\n") // the shared server and one stack
	others := sharedOthers(t, h, d)
	d.Session("1.1", sharedCheck(`echo 1.1 >row; p=${DATABASE_URL##*:}; echo "${p%%/*}" >"$FAKEDOCKER_DIR/port"; `+
		`touch "$FAKEDOCKER_DIR/in.1.1"; await 3 in.; await 1 fresh.1.2; grep 1.1 row`))
	d.Session("1.2", sharedCheck(`echo 1.2 >row; touch "$FAKEDOCKER_DIR/in.1.2"; await 3 in.`)+`
wavego check --services db --fresh -- sh scripts/db.sh run 'grep migrated schema; test ! -e row; touch "$FAKEDOCKER_DIR/fresh.1.2"'`)
	d.Session("1.3", `export DB_PORT=5433
wavego check --services db -- sh -euc 'echo "url: ${DATABASE_URL-}" >"$FAKEDOCKER_DIR/url.1.3"; exec "$@"' sh `+
		InDB("1.3", `touch "$FAKEDOCKER_DIR/in.1.3"; await 3 in.`))
	d.Session("2.1", `i=0
while [ -n "$(docker ps -aq --filter publish=$(cat "$FAKEDOCKER_DIR/port"))" ]; do
	i=$((i + 1))
	[ "$i" -lt 600 ] || { echo "the shared server is still up"; exit 1; }
	sleep 0.1
done`)

	mustRun(t, h, 0, "run", Plan, "--all")
	assertSharedDone(t, h, d, batches)
	others()

	s := d.State()
	for _, project := range []string{sharedServerProject(t, h), StackProject("1.3")} {
		if ops := sharedOps(s, project); !reflect.DeepEqual(ops, []string{"start", "stop", "remove"}) {
			t.Errorf("containers of %s: %q, want one, started once and removed", project, ops)
		}
	}
	for _, p := range []string{"1.1", "1.2", "2.1"} {
		if ops := sharedOps(s, StackProject(p)); len(ops) != 0 {
			t.Errorf("%s had a stack of its own: %q", p, ops)
		}
	}
	if url := sharedFileText(d, "url.1.3"); url != "url:" {
		t.Errorf("1.3 saw %q, want no DATABASE_URL: it has its own server", url)
	}
	name := func(p string) string { return shared.Name(Prefix, core.PackageID(p)) }
	want := []string{"template", "create " + name("1.1"), "drop " + name("1.1"),
		"create " + name("1.2"), "drop " + name("1.2"), "create " + name("1.2"), "drop " + name("1.2")}
	if got := strings.Split(sharedFileText(d, "db.log"), "\n"); !reflect.DeepEqual(sorted(got), sorted(want)) {
		t.Errorf("the repository's commands ran as %q, want %q in some order", got, want)
	}
	_, evs := state(t, h)
	if n := count(evs, core.EvServicesExtra, ""); n != 0 {
		t.Errorf("%d services.extra events, want none", n)
	}
	stopped, done := -1, -1
	for i, e := range evs {
		var sh core.SharedData
		switch {
		case e.Type == core.EvShared && e.Decode(&sh) == nil && sh.State == core.SharedStopped:
			stopped = i
		case e.Type == core.EvPkgFinalized && e.Pkg == "2.1":
			done = i
		}
	}
	if stopped < 0 || done < 0 || stopped > done {
		t.Errorf("the shared server stopped at event %d and 2.1 ended at %d, want it stopped first", stopped, done)
	}
	if up, ok := firstStack(stackEventsOf(t, evs, "1.3"), core.ContainersUp); !ok || !reflect.DeepEqual(up.Services, []string{"db"}) {
		t.Errorf("1.3: containers events %q, want db up", stackStates(stackEventsOf(t, evs, "1.3")))
	}
	if t.Failed() {
		t.Log(dump(t, h))
	}
}

// TestE2EV235KillAndResume: 1.2 stops and its database goes while the others keep the server; then the supervisor is
// killed while 1.1 tests and 1.3 has a database. The server outlives it. The resume removes it before anything else
// starts, and every package gets a new database on a new server.
func TestE2EV235KillAndResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2", "1.3"}
	h, d := sharedHarness(t, [][]string{pkgs}, "# services: db\n", nil)
	others := sharedOthers(t, h, d)
	// After the resume each session notes the run's server as it is before any of them has made a check.
	again := `if [ -e "$FAKEDOCKER_DIR/killed" ]; then
	docker ps -aq --filter label=com.docker.compose.project=$(cat "$FAKEDOCKER_DIR/killed") >"$FAKEDOCKER_DIR/up.$WAVEGO_PKG"
	touch "$FAKEDOCKER_DIR/noted.$WAVEGO_PKG"
	await 3 noted.
	` + sharedCheck("grep migrated schema; test ! -e row") + `
	exit 0
fi
`
	d.Session("1.1", again+sharedCheck(`echo 1.1 >row; touch "$FAKEDOCKER_DIR/in.1.1"; exec sleep 100`))
	d.Session("1.2", again+"await 2 in.\n"+sharedCheck("echo 1.2 >row"))
	d.Session("1.3", again+sharedCheck("echo 1.3 >row")+`
touch "$FAKEDOCKER_DIR/in.1.3"
exec sleep 100`)
	h.Script("1.2", []Step{{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: needs a person\n"}})

	id := detached(t, h, "run", Plan, "--all")
	waitFor(t, h, "the end of 1.2", func(evs []core.Event) bool {
		all, _ := sharedEventsOf(t, evs)
		return slices.Contains(all, "dropped 1.2") && count(evs, core.EvPkgFinalized, "1.2") > 0
	})
	project := sharedServerProject(t, h)
	s := d.State()
	if ops := sharedOps(s, project); !reflect.DeepEqual(ops, []string{"start"}) {
		t.Errorf("the server after the end of 1.2: %q, want it up", ops)
	}
	if ls := stackLeasesLeft(t, h); len(ls) != 1 || ls[0].Class != core.ServiceClass([]string{"db"}, true) {
		t.Errorf("container leases during the run: %+v, want the one of the server", ls)
	}
	pids := startedPIDs(t, h)
	if len(pids) != 1 {
		t.Fatalf("supervisor pids %v, want one", pids)
	}
	if err := syscall.Kill(pids[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitGonePID(t, pids[0])
	if left := h.waitGone(20 * time.Second); len(left) != 0 { // the sessions end with their supervisor
		t.Fatalf("still running after the kill: %v", left)
	}
	s = d.State()
	if !slices.Contains(s.Up(), project) {
		t.Fatalf("up after the kill: %v, want %s too, which nobody was there to stop", s.Up(), project)
	}
	before := len(s.Changes)
	h.write(filepath.Join(d.Dir, "killed"), project)
	h.Script("1.2", donePkg("1.2"))
	h.Script("1.2.resume", donePkg("1.2"))

	mustRun(t, h, 0, "resume", id)
	assertSharedDone(t, h, d, [][]string{pkgs})
	others()
	for _, p := range pkgs {
		if !d.Has("up."+p) || sharedFileText(d, "up."+p) != "" {
			t.Errorf("the server when the resumed session of %s started: %q, want none", p, sharedFileText(d, "up."+p))
		}
	}
	var ops []string
	ids := map[string]bool{}
	for _, c := range d.State().Changes[before:] {
		if c.Project != project {
			t.Errorf("the resume changed a container of %s: %s", c.Project, c.Op)
		}
		ops, ids[c.ID] = append(ops, c.Op), true
	}
	if !reflect.DeepEqual(ops, []string{"stop", "remove", "start", "stop", "remove"}) || len(ids) != 2 {
		t.Errorf("containers of the server after the kill: %q of %d container(s), want the old one removed first, then a new one",
			ops, len(ids))
	}
	// Of the whole run: what the killed supervisor had not read yet of its checks' events, the resume reads.
	_, evs := state(t, h)
	all, _ := sharedEventsOf(t, evs)
	want := []string{"up", "dropped 1.2", "up", "stopped"}
	for _, p := range pkgs {
		want = append(want, "created "+p, "created "+p, "dropped "+p)
	}
	if !reflect.DeepEqual(sorted(all), sorted(want)) {
		t.Errorf("shared events of the run: %q, want %q in some order", all, want)
	}
	if log := strings.Split(sharedFileText(d, "db.log"), "\n"); len(slices.DeleteFunc(log, func(l string) bool { return l != "template" })) != 2 {
		t.Errorf("prepare did not run once for each server:\n%s", sharedFileText(d, "db.log"))
	}
	if t.Failed() {
		t.Log(dump(t, h))
	}
}
