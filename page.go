package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// The Formatters & Linters page (flint's own, feature code-tools): this file sends it the tools
// (code-tools), what can be installed (code-tools-catalog) and the registries (rows in the state
// "registry"), and does what the user chooses there ("0 code-tool-action ACTION ID").
const (
	featureCodeTools       = "code-tools"
	featureProviderDefault = "provider-default"
	registryID             = "registry:" // a registry row's id starts so
	ignoredFile            = "ignored"
)

type page struct {
	f      *formatExt
	src    *sources
	client *http.Client
	wake   chan struct{}
	mu     sync.Mutex
	busy   map[string]bool   // tools being installed
	failed map[string]string // why the last install of a tool failed
}

type toolRow struct{ state, id, langs, name, version, latest, source, path, errorT string }

func (p *page) changed() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// uses is what a tool is chosen for: the languages it formats and the ones it lints
func uses(c *choices, t *tool) (formats, lints []string) {
	for _, lang := range t.langs {
		if f := c.formatterFor(lang); f != nil && f.name == t.name {
			formats = append(formats, lang)
		}
		for _, l := range c.lintersFor(lang) {
			if l.name == t.name {
				lints = append(lints, lang)
			}
		}
	}
	return
}

func (p *page) ignored() map[string]bool {
	out := map[string]bool{}
	data, _ := os.ReadFile(filepath.Join(p.f.state, ignoredFile))
	for _, n := range strings.Fields(string(data)) {
		out[n] = true
	}
	return out
}

func whereText(from string, pkg *masonPackage) string {
	switch from {
	case fromProject:
		return "the project's own"
	case fromInstalled:
		if pkg != nil && pkg.from != "" {
			return "installed from " + pkg.from
		}
		return "installed here"
	case fromPath:
		return "on your PATH"
	}
	return ""
}

// rows is the page's list: every tool that is here or chosen, then the registries
func (p *page) rows() []toolRow {
	c := p.f.choices()
	p.f.mu.Lock()
	project := p.f.project
	p.f.mu.Unlock()
	ignored := p.ignored()
	var out []toolRow
	for _, t := range allTools() {
		path, from := find(t, "", project, p.f.state)
		formats, lints := uses(c, t)
		inUse := len(formats)+len(lints) > 0
		p.mu.Lock()
		busy, failed := p.busy[t.name], p.failed[t.name]
		p.mu.Unlock()
		if path == "" && !inUse && !busy && failed == "" {
			continue // not here: Browse offers it
		}
		var pkg *masonPackage
		if t.pkg != "" {
			pkg = p.src.named(t.pkg)
		}
		r := toolRow{id: t.name, name: t.name, path: path, langs: strings.Join(t.langs, ", ")}
		r.source = t.kind()
		if w := whereText(from, pkg); w != "" {
			r.source += " · " + w
		}
		if inUse {
			// the languages it is used for (the page's badge is the first of them)
			seen := map[string]bool{}
			var used []string
			for _, l := range append(append([]string{}, formats...), lints...) {
				if !seen[l] {
					seen[l] = true
					used = append(used, l)
				}
			}
			r.langs = strings.Join(used, ", ")
		}
		latest := ""
		if pkg != nil {
			latest = pkg.version()
		}
		switch from {
		case fromInstalled:
			r.version = installedHere(p.f.state, path)
			if newerVersion(r.version, latest) {
				r.latest = latest
			}
		case "":
		default:
			r.version = displayVersion(versionSoon(path, p.changed), latest)
		}
		switch {
		case busy:
			r.state = "installing"
		case path == "" && failed != "":
			r.state, r.errorT = "failed", failed
		case path == "":
			r.state, r.errorT = "missing", "It is chosen in format.ini but is not installed: Browse installs it."
		case inUse:
			r.state = "running"
		case from == fromInstalled:
			r.state = "off"
		default:
			if ignored[t.name] {
				continue
			}
			r.state = "found"
		}
		if failed != "" && r.errorT == "" {
			r.errorT = failed
		}
		out = append(out, r)
	}
	if p.f.ext.Has(featureCodeToolLanguages) {
		out = append(out, p.languageRows()...)
	}
	return append(out, p.registryRows()...)
}

// registryRows is mason-registry, then the user's own (path: where it is, which the page can remove)
func (p *page) registryRows() []toolRow {
	tag := "not fetched yet"
	if data, _ := os.ReadFile(filepath.Join(p.f.state, registryFile+".release")); len(data) > 0 {
		tag = strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	}
	out := []toolRow{{state: "registry", id: registryID + "mason-registry", name: "mason-registry", version: tag,
		source: "github.com/mason-org/mason-registry · versions at least a week old"}}
	p.src.mu.Lock()
	defer p.src.mu.Unlock()
	for _, r := range p.src.regs {
		n := 0
		for i := range p.src.pkgs[r.name] {
			pk := &p.src.pkgs[r.name][i]
			if toolNamed(pk.Name) != nil {
				n++
			}
		}
		word := " tools"
		if n == 1 {
			word = " tool"
		}
		out = append(out, toolRow{state: "registry", id: registryID + r.name, name: r.name, version: strconv.Itoa(n) + word,
			source: r.where, path: r.where, errorT: p.src.errs[r.name]})
	}
	return out
}

func encodeRows(rows []toolRow) []byte {
	var b bytes.Buffer
	b.WriteString(strconv.Itoa(len(rows)) + "\n")
	for _, r := range rows {
		fields := []string{r.id, r.langs, r.name, r.version, r.latest, r.source, r.path, r.errorT}
		b.WriteString(r.state)
		for i, f := range fields {
			fields[i] = oneLine(f)
			b.WriteString(" " + strconv.Itoa(len(fields[i])))
		}
		b.WriteByte('\n')
		for _, f := range fields {
			b.WriteString(f)
		}
	}
	return b.Bytes()
}

// oneLine keeps a field to one line of at most 4096 bytes
func oneLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "\x00", "").Replace(s)
	if len(s) > 4096 {
		s = s[:4096]
	}
	return s
}

// catalog is what Browse offers: every tool that a registry has a package for
func (p *page) catalog(rows []toolRow) []byte {
	have := map[string]bool{}
	for _, r := range rows {
		if r.state != "registry" && r.path != "" {
			have[r.id] = true
		}
	}
	var entries bytes.Buffer
	n := 0
	list := allTools()
	sort.SliceStable(list, func(i, j int) bool { return list[i].name < list[j].name })
	for _, t := range list {
		if t.pkg == "" {
			continue
		}
		pkg := p.src.named(t.pkg)
		if pkg == nil {
			continue
		}
		state, note := "available", ""
		if have[t.name] {
			state = "installed"
		} else if _, err := planInstall(p.f.state, pkg, t.program()); err != nil {
			state, note = "unsupported", err.Error()
		}
		desc := pkg.Description
		if desc == "" {
			desc = t.desc
		}
		fields := []string{t.name, t.kind() + ": " + desc, strings.Join(t.langs, ", "), pkg.sourceText() + " · " + pkg.from, pkg.version(), note}
		entries.WriteString(state)
		for i, f := range fields {
			fields[i] = oneLine(f)
			entries.WriteString(" " + strconv.Itoa(len(fields[i])))
		}
		entries.WriteByte('\n')
		for _, f := range fields {
			entries.WriteString(f)
		}
		n++
	}
	tag := "mason-registry"
	if data, _ := os.ReadFile(filepath.Join(p.f.state, registryFile+".release")); len(data) > 0 {
		tag += " " + strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	}
	var b bytes.Buffer
	b.WriteString(strconv.Itoa(n) + " " + strconv.Itoa(len(tag)) + "\n" + tag)
	b.Write(entries.Bytes())
	return b.Bytes()
}

// start sends the list and the catalog at once, after changes, and every two minutes (a tool
// installed by hand shows up)
func (p *page) start() {
	if !p.f.ext.Has(featureCodeTools) {
		return
	}
	p.src.reload(p.f.state, p.client)
	startRegistry(p.src.mason, p.f.state, p.changed)
	go func() {
		var last, lastCat []byte
		tick := time.NewTicker(2 * time.Minute)
		for {
			rows := p.rows()
			if body := encodeRows(rows); !bytes.Equal(body, last) {
				if _, err := p.f.ext.Request("code-tools", body, strconv.Itoa(len(body))); err == nil {
					last = body
				} else {
					p.f.ext.Logf("code-tools: %v", err)
				}
			}
			if cat := p.catalog(rows); !bytes.Equal(cat, lastCat) {
				if _, err := p.f.ext.Request("code-tools-catalog", cat, strconv.Itoa(len(cat))); err == nil {
					lastCat = cat
				} else {
					p.f.ext.Logf("code-tools-catalog: %v", err)
				}
			}
			select {
			case <-p.wake:
				time.Sleep(150 * time.Millisecond)
			case <-tick.C:
			}
		}
	}()
}

// event takes "0 code-tool-action ACTION ID"
func (p *page) event(ev flintext.Event) bool {
	if ev.Name != "code-tool-action" {
		return false
	}
	if len(ev.Args) >= 2 {
		go p.action(ev.Args[0], strings.Join(ev.Args[1:], " "))
	}
	return true
}

func (p *page) userFile() string { return filepath.Join(p.f.state, "format.ini") }

// defaultFormatter tells flint this extension formats lang by default (or no longer does), so that
// saving does not stop to ask between it and the language's server
func (p *page) defaultFormatter(lang string, on bool) {
	if !p.f.ext.Has(featureProviderDefault) {
		return
	}
	word := "off"
	if on {
		word = "on"
	}
	if _, err := p.f.ext.Request("provider-default", nil, "format", strings.ReplaceAll(lang, " ", "_"), word); err != nil {
		p.f.ext.Logf("provider-default format %s %s: %v", lang, word, err)
	}
}

// use makes a tool the formatter of its languages and adds it to their linters
func (p *page) use(t *tool) error {
	c := loadChoices(p.f.state, "")
	for _, lang := range t.langs {
		if t.formats() {
			if err := writeChoice(p.userFile(), "formatters", lang, t.name); err != nil {
				return err
			}
			p.defaultFormatter(lang, true)
		}
		if t.lints() {
			names := c.linters[lang]
			has := false
			for _, n := range names {
				has = has || n == t.name
			}
			if !has {
				if err := writeChoice(p.userFile(), "linters", lang, strings.Join(append(names, t.name), ", ")); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// drop takes a tool out of the user's choices
func (p *page) drop(t *tool) error {
	c := loadChoices(p.f.state, "")
	for lang, name := range c.formatter {
		if name == t.name {
			if err := writeChoice(p.userFile(), "formatters", lang, ""); err != nil {
				return err
			}
			p.defaultFormatter(lang, false)
		}
	}
	for lang, names := range c.linters {
		var rest []string
		for _, n := range names {
			if n != t.name {
				rest = append(rest, n)
			}
		}
		if len(rest) != len(names) {
			if err := writeChoice(p.userFile(), "linters", lang, strings.Join(rest, ", ")); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *page) action(action, id string) {
	defer p.changed()
	defer p.f.reload()
	if action == "add-registry" {
		p.addRegistry()
		return
	}
	if name, ok := strings.CutPrefix(id, registryID); ok {
		if action == "remove" {
			p.removeRegistry(name)
		}
		return
	}
	if lang, ok := strings.CutPrefix(id, languageID); ok {
		if _, err := p.languageAction(action, lang); err != nil {
			p.f.ext.Toast("Cannot change " + lang + ": " + err.Error())
		}
		return
	}
	t := toolNamed(id)
	if t == nil {
		return
	}
	var err error
	switch action {
	case "enable", "use":
		err = p.use(t)
	case "disable":
		err = p.drop(t)
	case "ignore":
		data, _ := os.ReadFile(filepath.Join(p.f.state, ignoredFile))
		err = os.WriteFile(filepath.Join(p.f.state, ignoredFile), append(data, []byte(t.name+"\n")...), 0o600)
	case "install":
		if p.install(t) {
			err = p.use(t)
		}
	case "update":
		p.install(t)
	}
	if err != nil {
		p.f.ext.Toast("Cannot change " + t.name + ": " + err.Error())
	}
}

// install installs a tool from its registry package into the state folder and notes where it is
func (p *page) install(t *tool) bool {
	pkg := p.src.named(t.pkg)
	if t.pkg == "" || pkg == nil {
		p.f.ext.Toast("No registry has " + t.name)
		return false
	}
	p.mu.Lock()
	if p.busy[t.name] {
		p.mu.Unlock()
		return false
	}
	p.busy[t.name] = true
	delete(p.failed, t.name)
	p.mu.Unlock()
	p.changed() // the row says installing
	fail := ""
	defer func() {
		p.mu.Lock()
		delete(p.busy, t.name)
		if fail != "" {
			p.failed[t.name] = fail
		}
		p.mu.Unlock()
	}()
	plan, err := planInstall(p.f.state, pkg, t.program())
	if err == nil {
		if p.f.ext.Has(flintext.FeatureProgress) {
			if pr, perr := p.f.ext.Progress("status", false, "Installing "+t.name+" "+pkg.version()); perr == nil {
				defer p.f.ext.ProgressEnd(pr)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		var bin string
		if bin, err = plan.run(ctx, p.client); err == nil {
			err = setInstalled(p.f.state, t.name, bin)
		}
	}
	if err != nil {
		fail = err.Error()
		p.f.ext.Toast("Installing " + t.name + " failed: " + fail)
		return false
	}
	p.f.ext.Toast(fmt.Sprintf("%s %s installed", t.name, pkg.version()))
	return true
}

// setInstalled notes a tool's program in installed.ini
func setInstalled(state, name, path string) error {
	all := installed(state)
	all[name] = path
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n + " = " + all[n] + "\n")
	}
	tmp := filepath.Join(state, "installed.ini.tmp")
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(state, "installed.ini"))
}

func (p *page) addRegistry() {
	where, err := p.f.ext.Ask("Registry: an https URL, or a folder or file on this machine")
	where = strings.TrimSpace(where)
	if err != nil || where == "" {
		return
	}
	if strings.HasPrefix(where, "~/") {
		if home := os.Getenv("FLINT_HOME"); home != "" {
			where = filepath.Join(home, where[2:])
		}
	}
	if err := checkWhere(where); err != nil {
		p.f.ext.Toast(err.Error())
		return
	}
	regs := readRegistries(p.f.state)
	for _, r := range regs {
		if r.where == where {
			p.f.ext.Toast("That registry is already listed, as " + r.name)
			return
		}
	}
	name := registryName(where, func(n string) bool {
		for _, r := range regs {
			if r.name == n {
				return true
			}
		}
		return false
	})
	// read it before it is listed: a registry that cannot be read is not added
	if _, err := fetchRegistry(p.f.state, userRegistry{name, where}, p.client); err != nil {
		why := err.Error()
		if os.IsPermission(err) {
			why = "flint lets this extension read only the project and its own folder: put the registry inside the project, or give an https URL"
		}
		p.f.ext.Toast("That registry cannot be read: " + why)
		return
	}
	if err := writeRegistries(p.f.state, append(regs, userRegistry{name, where})); err != nil {
		p.f.ext.Toast("Cannot add the registry: " + err.Error())
		return
	}
	p.src.reload(p.f.state, p.client)
	p.src.mu.Lock()
	why := p.src.errs[name]
	n := len(p.src.pkgs[name])
	p.src.mu.Unlock()
	if why != "" && n == 0 {
		p.f.ext.Toast("Registry " + name + " added, but it cannot be read: " + why)
		return
	}
	word := "packages"
	if n == 1 {
		word = "package"
	}
	p.f.ext.Toast(fmt.Sprintf("Registry %s added: %d %s", name, n, word))
}

func (p *page) removeRegistry(name string) {
	var rest []userRegistry
	for _, r := range readRegistries(p.f.state) {
		if r.name != name {
			rest = append(rest, r)
		}
	}
	if err := writeRegistries(p.f.state, rest); err != nil {
		p.f.ext.Toast("Cannot remove the registry: " + err.Error())
		return
	}
	os.Remove(filepath.Join(p.f.state, "registries", name+".json"))
	p.src.reload(p.f.state, p.client)
	p.f.ext.Toast("Registry " + name + " removed")
}
