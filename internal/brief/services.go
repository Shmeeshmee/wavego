package brief

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	sharedsvc "github.com/Shmeeshmee/wavego/internal/shared"
)

// ServicesRule is a prompt's one rule on what a session may start with Docker: nothing for "none", the whole
// stack for "all", else exactly the named services of the repository's compose file. Services run only while a check
// needs them (v2.34 SPEC C1 to C3), so the rule gives the check's flag; heldBySession is containers.mode =
// "session", where the session starts them itself. They run in the worktree's own compose project, but for those f
// shares among the packages of the run (v2.35 SPEC H3); f nil: none.
func ServicesRule(services []string, heldBySession bool, f *sharedsvc.File) string {
	var names []string
	all := false
	for _, s := range services {
		s, _ = core.OwnService(s) // the plan's word for wavego; the session names the service
		switch {
		case s == core.ServicesAll:
			all = true
		case s == core.ServicesNone, s == "", slices.Contains(names, s):
		default:
			names = append(names, s)
		}
	}
	const head = "## Services\n\n"
	if !all && len(names) == 0 {
		return head + "Start no container: no `docker compose up`, no `docker run`. This package needs none; tests " +
			"that need a service are out of its scope, so say so in the report instead."
	}
	list := codeList(names)
	if heldBySession {
		if all {
			return head + "You may start the whole stack of the repository's compose file, in this worktree's own compose " +
				"project: run `docker compose up -d` from the worktree, never from another checkout."
		}
		return head + fmt.Sprintf("You may start exactly these services of the repository's compose file: %s, in this "+
			"worktree's own compose project: run `docker compose up -d %s` from the worktree. Start nothing else, no "+
			"other service and no `docker run`.", list, strings.Join(names, " "))
	}

	var together, own []string
	if f != nil {
		together, own = f.Uses(services)
	}
	where := ", in this worktree's own compose project. "
	switch {
	case len(together) > 0 && (len(own) > 0 || all):
		where = fmt.Sprintf(". %s: shared by the packages of this run. The rest: in this worktree's own compose project. ", codeList(together))
	case len(together) > 0:
		where = ", shared by the packages of this run. "
	}
	if all {
		return head + "You may use the whole stack of the repository's compose file" + where +
			checkServicesRule("all", "Name single services instead of `all` when the command needs only those.") + sharedRule(f, together)
	}
	return head + "You may use exactly these services of the repository's compose file: " + list + where +
		checkServicesRule(strings.Join(names, ","), "Any other service is refused; leave out those the command does not need.") +
		sharedRule(f, together)
}

// codeList is names as code, joined by commas.
func codeList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = "`" + n + "`"
	}
	return strings.Join(quoted, ", ")
}

// checkServicesRule is how a session uses its services through `wavego check`: value is the longest --services
// value it may give, which says what else it may put there.
func checkServicesRule(value, which string) string {
	flag := "wavego check --services " + value
	return "wavego starts them for the check that needs them and stops them when they are idle:\n\n" +
		"- Never start or stop a container by hand: no `docker compose up`, no `docker compose down`, no `docker run`.\n" +
		"- Run every command that needs a service as `" + flag + " -- <command>`, also where a plan or a prompt gives " +
		"the check without the flag. " + which + " Run checks that need no service without it.\n" +
		"- Give the command tool its longest time limit for such a check: it may first wait for room, then for the " +
		"services to start.\n" +
		"- Exit status 75 is not a failed check: there was no room for the containers yet. Run the same command again, " +
		"at once and unchanged, until it runs; your place in the queue is kept for a few minutes only.\n" +
		"- \"Connection refused\", or a host name that is not found, in a test means that the `--services` flag is " +
		"missing or does not name that service. Fix the command, not the code.\n" +
		"- Write the code and the unit tests first, then run the checks that need services together, one right after " +
		"the other: the services stay up for a short time between them, and other packages wait for their memory.\n" +
		"- For work by hand with a service, such as a look into a database, add `--hold`: `" + flag +
		" --hold 10m -- <command>` keeps it up that long after the command, at most 30m. Hold only for that."
}

// sharedRule is what a session has to know of the shared services it may use (v2.35 SPEC H3): the variables, that
// the tests take their address from them, and --fresh. "" when it uses none.
func sharedRule(f *sharedsvc.File, together []string) string {
	if len(together) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nShared services (%s), one server for all packages of this run:\n\n", codeList(together))
	var vars []string
	for _, e := range f.Env {
		name, _, _ := strings.Cut(e, "=")
		vars = append(vars, name)
	}
	if len(vars) > 0 {
		fmt.Fprintf(&b, "- A check whose `--services` names one of them has these variables set for its command: %s.\n"+
			"- A test must take the address, the port and the names it uses from these variables. The port is not the one in the "+
			"compose file, and at a fixed address such as `localhost:5432` another server may answer. \"Connection refused\" in "+
			"spite of the flag means that the code or its test settings do not read the variable: fix that.\n", codeList(vars))
	} else {
		fmt.Fprintf(&b, "- `%s` sets no variable with their address, so a test cannot find them: say so in the report.\n", sharedsvc.Path)
	}
	if f.Create != "" {
		fmt.Fprintf(&b, "- Your part of the server is made at your first check and stays for your later ones, with the data they left. "+
			"To start from a new one, as after a changed migration, add `--fresh`: `wavego check --services %s --fresh -- <command>` "+
			"drops it and makes it again first.\n"+
			"- When making it fails, the check fails with the last lines of that command: read those, not the tests.\n",
			strings.Join(together, ","))
	}
	b.WriteString("- Other packages use the same server at this moment: never change its settings, and never remove or empty what is not " +
		"yours. When the work needs that, say in the report that the plan should give this package its own server (`own:" + together[0] + "`).")
	return b.String()
}

// OwnWarnings warns about each "own:" of the plan's services that changes nothing, because f (nil: no file) does not
// share the service: one line per service, with the places that say it. ids are the packages looked at; nil: all.
func OwnWarnings(p *core.Plan, f *sharedsvc.File, ids []core.PackageID) []string {
	places := map[string][]string{}
	var order []string
	look := func(where string, services []string) {
		for _, w := range services {
			s, own := core.OwnService(w)
			if !own || f != nil && slices.Contains(f.Shared, s) {
				continue
			}
			if places[s] == nil {
				order = append(order, s)
			}
			places[s] = append(places[s], where)
		}
	}
	look("# services:", p.Services)
	if _, set := plan.IntegrationServices(p); set {
		look("# integrate-services:", p.IntegrateServices)
	}
	for _, pk := range p.Packages {
		if ids == nil || slices.Contains(ids, pk.ID) {
			look("package "+string(pk.ID), pk.Services)
		}
	}
	var out []string
	for _, s := range order {
		out = append(out, fmt.Sprintf("own:%s (%s) changes nothing: %s does not share %s, so every package has its own",
			s, strings.Join(places[s], ", "), sharedsvc.Path, s))
	}
	return out
}
