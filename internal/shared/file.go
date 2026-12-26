// Package shared is the services that the packages of one run share: the repository's file that says what can
// be shared, and the compose project that runs it (v2.35).
package shared

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

// Path is where a repository keeps the file, with slashes, from its root.
const Path = ".wavego/services.conf"

// maxName is the longest name of Name: it fits an identifier of the usual databases with room for a suffix.
const maxName = 48

// File is a repository's services.conf (v2.35 SPEC H1).
type File struct {
	Shared  []string // the compose services that may be shared, in the order of the file
	Env     []string // NAME=value with its placeholders, in the order of the file
	Create  string   // makes what one package needs; "": nothing to make
	Drop    string   // removes it; "": nothing to remove
	Prepare string   // runs once per run, before the first Create; "": nothing to prepare

	compose []string // every service of the compose file, for "all"
}

var (
	headerLine  = regexp.MustCompile(`^#\s*([A-Za-z][A-Za-z0-9-]*)\s*:\s*(.*)$`)
	serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// token is what is replaced in a line: ${NAME} and $NAME, or {word} and {word:rest}. The first two come
	// first, so that ${name} is always a variable. Other braces, such as those of JSON or of a shell's
	// { list; }, are text.
	token = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_-]*)(:[^{}]*)?\}`)
)

// Load reads the file of the checkout at root and checks it against the checkout's compose file. A repository
// without the file gives nil, nil. Errors name the file and the line.
func Load(root string) (*File, error) {
	path := filepath.Join(root, filepath.FromSlash(Path))
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	services, err := dockerx.New().ComposeServices(root)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if services == nil {
		services = []string{} // no compose file: no service that the file could name
	}
	f, err := Parse(data, services)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Parse reads the text of the file. composeServices are the services of the repository's compose file; nil
// means they are not known, and every service name is taken as given. Errors name the line.
func Parse(data []byte, composeServices []string) (*File, error) {
	f := &File{compose: slices.Clone(composeServices)}
	first := map[string]int{} // the line of each key but env, and of each variable as "env NAME"
	type portUse struct {
		line    int
		service string
	}
	var ports []portUse

	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if n == 1 {
			line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		}
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "#") {
			return nil, fmt.Errorf("line %d: %q does not start with #; write every line like \"# shared: db\"", n, line)
		}
		m := headerLine.FindStringSubmatch(line)
		if m == nil {
			continue // a comment
		}
		key, val := strings.ToLower(m[1]), strings.TrimSpace(m[2])
		fail := func(err error) (*File, error) { return nil, fmt.Errorf("line %d: %s: %w", n, key, err) }
		switch key {
		case "shared", "env", "create", "drop", "prepare":
		default:
			return nil, fmt.Errorf("line %d: unknown key %q; the keys are shared, env, create, drop and prepare "+
				"(a comment may not start with one word and a colon)", n, m[1])
		}
		if val == "" {
			return fail(errors.New("no value; write one or remove the line"))
		}
		once := key
		if key == "env" {
			name, _, ok := strings.Cut(val, "=")
			if !ok || !envName.MatchString(name) {
				return fail(fmt.Errorf("%q is not a variable; write it like NAME=value", val))
			}
			once = "env " + name
		}
		if l, ok := first[once]; ok {
			return nil, fmt.Errorf("line %d: a second %s (the first is on line %d); keep one", n, once, l)
		}
		first[once] = n

		switch key {
		case "shared":
			names, err := sharedNames(val, composeServices)
			if err != nil {
				return fail(err)
			}
			f.Shared = names
		case "env":
			used, err := checkEnv(val)
			if err != nil {
				return fail(err)
			}
			for _, s := range used {
				ports = append(ports, portUse{n, s})
			}
			f.Env = append(f.Env, val)
		case "create", "drop":
			if err := checkCommand(val, true); err != nil {
				return fail(err)
			}
			if key == "create" {
				f.Create = val
			} else {
				f.Drop = val
			}
		case "prepare":
			if err := checkCommand(val, false); err != nil {
				return fail(err)
			}
			f.Prepare = val
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("line %d: %w", n+1, err)
	}
	if _, ok := first["shared"]; !ok && len(first) > 0 {
		least := n
		for _, l := range first {
			least = min(least, l)
		}
		return nil, fmt.Errorf("line %d: no \"# shared:\" line, so nothing uses this one; add one such as \"# shared: db\"", least)
	}
	// After the loop: an env line may come before the shared line.
	for _, p := range ports {
		if !slices.Contains(f.Shared, p.service) {
			return nil, fmt.Errorf("line %d: env: {port:...} names the service %q, which is not shared (shared: %s); "+
				"fix the name or add it to the shared line", p.line, p.service, strings.Join(f.Shared, ", "))
		}
	}
	return f, nil
}

// splitNames splits a list of service names as a plan does.
func splitNames(val string) []string {
	return strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == ';' })
}

func sharedNames(val string, known []string) ([]string, error) {
	var names []string
	for _, s := range splitNames(val) {
		switch {
		case !serviceName.MatchString(s) || strings.EqualFold(s, core.ServicesAll) || strings.EqualFold(s, core.ServicesNone):
			return nil, fmt.Errorf("%q is not the name of a compose service; give names such as db cache", s)
		case known != nil && !slices.Contains(known, s):
			has := strings.Join(known, ", ")
			if has == "" {
				has = "none"
			}
			return nil, fmt.Errorf("unknown service %q: the compose file does not have it (it has %s)", s, has)
		case !slices.Contains(names, s):
			names = append(names, s)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("no service; give names such as db cache")
	}
	return names, nil
}

// checkEnv checks the placeholders of an env line and returns the services whose ports it uses.
func checkEnv(val string) ([]string, error) {
	var used []string
	for _, m := range token.FindAllStringSubmatch(val, -1) {
		word, rest := m[3], m[4]
		switch {
		case word == "": // $NAME
		case word == "name" && rest == "":
		case word == "port":
			service, _, err := portOf(rest)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", m[0], err)
			}
			used = append(used, service)
		default:
			return nil, fmt.Errorf("unknown placeholder %s; use {name} or {port:<service>:<port>}", m[0])
		}
	}
	return used, nil
}

// checkCommand checks the placeholders of a command: {name}, where a package is there to be named.
func checkCommand(val string, named bool) error {
	for _, m := range token.FindAllStringSubmatch(val, -1) {
		word, rest := m[3], m[4]
		switch {
		case word == "": // a variable, the shell's
		case word == "name" && rest == "":
			if !named {
				return errors.New("{name} is a package's, and this runs once for the whole run; remove it")
			}
		case word == "port":
			return fmt.Errorf("%s only works in an env line; set a variable there and use it here as $NAME", m[0])
		default:
			return fmt.Errorf("unknown placeholder %s; a command has {name} only (put spaces inside braces meant for the shell)", m[0])
		}
	}
	return nil
}

// portOf reads the ":<service>:<port>" of a port placeholder.
func portOf(rest string) (service string, port int, err error) {
	service, p, ok := strings.Cut(strings.TrimPrefix(rest, ":"), ":")
	port, perr := strconv.Atoi(p)
	if !ok || !serviceName.MatchString(service) || perr != nil || port < 1 || port > 65535 {
		return "", 0, errors.New("not a port; write it like {port:db:5432}")
	}
	return service, port, nil
}

// Name is the name of what package pkg of a run has in the shared services: wgo_<prefix>_<package> in small
// letters, digits and _, at most 48 characters, so that no shell or database reads anything in it. The dots of
// a package id become _; an id that loses more than that, and a name that is cut, ends in a short part made
// from the whole name, so that no two packages of a run have the same one.
func Name(prefix string, pkg core.PackageID) string {
	id, exact := plain(string(pkg))
	pre, _ := plain(prefix) // the same for every package of a run
	name := "wgo_" + pre + "_" + id
	if exact && len(name) <= maxName {
		return name
	}
	sum := sha256.Sum256([]byte(prefix + "\x00" + string(pkg)))
	end := "_" + hex.EncodeToString(sum[:4])
	return name[:min(len(name), maxName-len(end))] + end
}

// plain is s in small letters, digits and _; exact is false when another text than s could give the same.
func plain(s string) (out string, exact bool) {
	exact = true
	b := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b = append(b, byte(r))
		case r == '.':
			b = append(b, '_')
		case r >= 'A' && r <= 'Z':
			b, exact = append(b, byte(r-'A'+'a')), false
		default:
			b, exact = append(b, '_'), false
		}
	}
	return string(b), exact
}

// Vars returns the env lines as NAME=value for the package's name. port gives the port on this machine of a
// service's port. $NAME and ${NAME} are read from this process's environment now, so the result holds what
// the file does not: it is for a command's environment, not for a log or an event. A variable that is not set
// is an error; a $ that starts no name is kept.
func (f *File) Vars(name string, port func(service string, port int) (int, error)) ([]string, error) {
	out := make([]string, 0, len(f.Env))
	for _, line := range f.Env {
		key, val, _ := strings.Cut(line, "=")
		var b strings.Builder
		at := 0
		// One pass: what a variable holds is not read again for placeholders.
		for _, m := range token.FindAllStringSubmatchIndex(val, -1) {
			group := func(i int) string {
				if m[2*i] < 0 {
					return ""
				}
				return val[m[2*i]:m[2*i+1]]
			}
			b.WriteString(val[at:m[0]])
			at = m[1]
			switch word := group(3); word {
			case "":
				v := group(1) + group(2)
				s, ok := os.LookupEnv(v)
				if !ok {
					return nil, fmt.Errorf("%s: env %s uses $%s, which is not set in the environment", Path, key, v)
				}
				b.WriteString(s)
			case "name":
				b.WriteString(name)
			case "port":
				service, inside, err := portOf(group(4))
				if err != nil {
					return nil, fmt.Errorf("%s: env %s: %w", Path, key, err)
				}
				p, err := port(service, inside)
				if err != nil {
					return nil, fmt.Errorf("%s: env %s: the port %d of %s: %w", Path, key, inside, service, err)
				}
				b.WriteString(strconv.Itoa(p))
			default:
				return nil, fmt.Errorf("%s: env %s: unknown placeholder %s", Path, key, group(0))
			}
		}
		b.WriteString(val[at:])
		out = append(out, key+"="+b.String())
	}
	return out, nil
}

// Command returns a command of the file for the package's name, to be run with `sh -c`. The shell reads the
// variables in it, ${name} too.
func (f *File) Command(line, name string) string {
	return token.ReplaceAllStringFunc(line, func(s string) string {
		if s == "{name}" {
			return name
		}
		return s
	})
}

// Uses splits a services value, of a plan or of a check, into the services a package shares and those it has
// for itself, each sorted. "own:db" is its own, also beside "db" or "all". "all" is every shared service, and
// the rest of the compose file as its own; for a File that was parsed without the compose file's services the
// rest is not known and left out.
func (f *File) Uses(services []string) (shared, own []string) {
	mine := map[string]bool{}
	var names []string
	for _, s := range services {
		name, isOwn := core.OwnService(strings.TrimSpace(s))
		switch {
		case name == "" || name == core.ServicesNone:
		case isOwn:
			mine[name] = true
			names = append(names, name)
		case name == core.ServicesAll:
			names = append(append(names, f.Shared...), f.compose...)
		default:
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, s := range slices.Compact(names) {
		if !mine[s] && slices.Contains(f.Shared, s) {
			shared = append(shared, s)
		} else {
			own = append(own, s)
		}
	}
	return shared, own
}
