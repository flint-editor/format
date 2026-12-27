package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// Registries of the user's own, besides mason-registry: STATE/registries.ini, "NAME = WHERE", where
// WHERE is an https URL or a folder or file on this machine (one the extension may read: flint lets
// it read the project and its own state folder, not the rest of the home folder). Each is a list of packages in
// mason-registry's own format (registry.json, or a .zip holding one). A package named like a tool
// this extension knows is run by the extension's own rule; any other needs a "flint" object that
// says how:
//
//	{"name": "acmefmt", "description": "…", "languages": ["Go"], "categories": ["Formatter"],
//	 "source": {"id": "pkg:github/acme/acmefmt@v1.2.0", "asset": […]}, "bin": {"acmefmt": "…"},
//	 "flint": {"format": ["--stdin", "{file}"], "lint": ["check", "-"], "output": "lines"}}
//
// format and lint are the arguments ({file} is the file's path; the text is on standard input and,
// for format, the result on standard output); output names how the linter's output reads: lines
// ("FILE:LINE:COL: MESSAGE", the default) or a tool whose JSON it writes (eslint, ruff, shellcheck,
// golangci-lint, hadolint, pylint, stylelint). languages are flint's names for them.
//
// The user's registries win over mason-registry, the first listed over the next. The list is the
// user's alone: it is never read from a project, since what a registry installs runs here.
type runRule struct {
	Format []string `json:"format"`
	Lint   []string `json:"lint"`
	Output string   `json:"output"`
}

type userRegistry struct{ name, where string }

const registriesFile = "registries.ini"

func readRegistries(state string) []userRegistry {
	f, err := os.Open(filepath.Join(state, registriesFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []userRegistry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out = append(out, userRegistry{strings.TrimSpace(k), strings.TrimSpace(v)})
		}
	}
	return out
}

func writeRegistries(state string, regs []userRegistry) error {
	var b strings.Builder
	b.WriteString("# Registries of formatters and linters besides mason-registry: NAME = an https URL, or a folder or file here\n")
	for _, r := range regs {
		b.WriteString(r.name + " = " + r.where + "\n")
	}
	tmp := filepath.Join(state, registriesFile+".tmp")
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(state, registriesFile))
}

// registryName is a short name for a registry: the last part of its address that says something
func registryName(where string, taken func(string) bool) string {
	name := ""
	if u, err := url.Parse(where); err == nil && u.Scheme == "https" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i := len(parts) - 1; i >= 0 && name == ""; i-- {
			if p := strings.TrimSuffix(strings.TrimSuffix(parts[i], ".zip"), ".json"); p != "" && p != "registry" && p != "releases" && p != "download" && p != "latest" {
				name = p
			}
		}
		if name == "" {
			name = u.Hostname()
		}
	} else {
		name = strings.TrimSuffix(filepath.Base(strings.TrimSuffix(filepath.Clean(where), "registry.json")), ".json")
	}
	var clean strings.Builder
	for _, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			clean.WriteRune(c)
		}
	}
	name = strings.Trim(clean.String(), ".")
	if name == "" || name == "mason-registry" {
		name = "registry"
	}
	base := name
	for i := 2; taken(name); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// checkWhere says why an address cannot be a registry, or nil
func checkWhere(where string) error {
	if strings.Contains(where, "://") {
		u, err := url.Parse(where)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("a registry's address is an https URL, or a folder or file on this machine")
		}
		return nil
	}
	if !filepath.IsAbs(where) {
		return errors.New("a folder is given by its whole path")
	}
	if _, err := os.Stat(where); err != nil {
		return errors.New("there is no " + where)
	}
	return nil
}

// fetchRegistry reads a user's registry: from its address, else the copy kept from the last time
func fetchRegistry(state string, r userRegistry, client *http.Client) ([]masonPackage, error) {
	var data []byte
	var err error
	kept := filepath.Join(state, "registries", r.name+".json")
	if strings.HasPrefix(r.where, "https://") {
		data, err = download(client, r.where, registryLimit)
		if err == nil && bytes.HasPrefix(data, []byte("PK")) {
			data, err = unzipOne(data, "registry.json")
		}
	} else {
		path := r.where
		if st, serr := os.Stat(path); serr == nil && st.IsDir() {
			path = filepath.Join(path, "registry.json")
		}
		data, err = os.ReadFile(path)
		if err == nil && len(data) > registryLimit {
			err = errors.New("the registry is too large")
		}
	}
	var pkgs []masonPackage
	if err == nil {
		pkgs, err = decodeRegistry(data)
	}
	if err != nil {
		old, rerr := os.ReadFile(kept)
		if rerr != nil {
			return nil, err
		}
		if pkgs, rerr = decodeRegistry(old); rerr != nil {
			return nil, err
		}
		for i := range pkgs {
			pkgs[i].from = r.name
		}
		return pkgs, err // the kept copy, and why the address gave nothing
	}
	os.MkdirAll(filepath.Dir(kept), 0o700)
	os.WriteFile(kept, data, 0o600)
	for i := range pkgs {
		pkgs[i].from = r.name
	}
	return pkgs, nil
}

var outputs = map[string]func([]byte, string, []byte) []flintext.Diagnostic{
	"": parseLines, "lines": parseLines, "eslint": parseEslint, "ruff": parseRuff, "shellcheck": parseShellcheck,
	"golangci-lint": parseGolangci, "hadolint": parseHadolint, "pylint": parsePylint, "stylelint": parseStylelint,
}

// toolOf is the tool a registry's package describes with its "flint" rule, or nil when it has none
// that can be run
func toolOf(p *masonPackage) *tool {
	if p.Flint == nil || (p.Flint.Format == nil && p.Flint.Lint == nil) || len(p.Bin) == 0 || len(p.Languages) == 0 {
		return nil
	}
	parse := outputs[p.Flint.Output]
	if p.Flint.Lint != nil && parse == nil {
		return nil
	}
	bin := p.Name
	if _, ok := p.Bin[bin]; !ok {
		var names []string
		for n := range p.Bin {
			names = append(names, n)
		}
		sort.Strings(names)
		bin = names[0]
	}
	return &tool{name: p.Name, bin: bin, pkg: p.Name, desc: p.Description, langs: p.Languages, format: p.Flint.Format,
		lint: p.Flint.Lint, parse: parse, extra: true}
}

// sources is where packages come from: the user's registries, in their order, then mason-registry
type sources struct {
	mason *registry
	mu    sync.Mutex
	regs  []userRegistry
	pkgs  map[string][]masonPackage // by registry
	errs  map[string]string
	at    map[string]time.Time
}

// reload reads the user's registries again and makes their tools known
func (s *sources) reload(state string, client *http.Client) {
	regs := readRegistries(state)
	pkgs, errs, at := map[string][]masonPackage{}, map[string]string{}, map[string]time.Time{}
	var found []*tool
	for _, r := range regs {
		list, err := fetchRegistry(state, r, client)
		if err != nil {
			errs[r.name] = err.Error()
		}
		pkgs[r.name], at[r.name] = list, time.Now()
		for i := range list {
			if t := toolOf(&list[i]); t != nil {
				known := false
				for _, b := range tools {
					known = known || b.name == t.name
				}
				for _, b := range found {
					known = known || b.name == t.name
				}
				if !known {
					found = append(found, t)
				}
			}
		}
	}
	s.mu.Lock()
	s.regs, s.pkgs, s.errs, s.at = regs, pkgs, errs, at
	s.mu.Unlock()
	extraMu.Lock()
	extra = found
	extraMu.Unlock()
}

// named is the package a tool installs from: the first of the user's registries that has it, else
// mason-registry's
func (s *sources) named(name string) *masonPackage {
	s.mu.Lock()
	for _, r := range s.regs {
		list := s.pkgs[r.name]
		for i := range list {
			if list[i].Name == name {
				s.mu.Unlock()
				return &list[i]
			}
		}
	}
	s.mu.Unlock()
	if p := s.mason.named(name); p != nil {
		if p.from == "" {
			p.from = "mason-registry"
		}
		return p
	}
	return nil
}
