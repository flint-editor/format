package main

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The page's By language table (feature code-tool-languages): a row in the state "language" for each
// language a tool here can format or lint. Its version is the formatter in use, its latest the
// linters; source and path are what could be, comma separated, a chosen one after "*". The page
// sends "format-N" or "lint-N" with the row's id: N counts those options from 1, 0 is none. A
// formatter is chosen in place of the one before; a linter is added, or taken out when it is in.
const (
	featureCodeToolLanguages = "code-tool-languages"
	languageID               = "lang:"
)

var languageMu sync.Mutex

// options is the tools that could format (or lint) lang: those found here, and any chosen
func (p *page) options(lang string, lint bool, chosen map[string]bool, project string) []*tool {
	var out []*tool
	for _, t := range allTools() {
		if !t.speaks(lang) || (lint && !t.lints()) || (!lint && !t.formats()) {
			continue
		}
		if path, _ := find(t, "", project, p.f.state); path == "" && !chosen[t.name] {
			continue
		}
		out = append(out, t)
	}
	return out
}

func marked(ts []*tool, chosen map[string]bool) string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.name
		if chosen[t.name] {
			names[i] = "*" + t.name
		}
	}
	return strings.Join(names, ",")
}

func (p *page) chosenFor(lang string) (format, lint map[string]bool, linters []string) {
	c := p.f.choices()
	format, lint = map[string]bool{}, map[string]bool{}
	if f := c.formatterFor(lang); f != nil {
		format[f.name] = true
	}
	for _, l := range c.lintersFor(lang) {
		lint[l.name] = true
		linters = append(linters, l.name)
	}
	return
}

func (p *page) languageRows() []toolRow {
	p.f.mu.Lock()
	project := p.f.project
	p.f.mu.Unlock()
	seen := map[string]bool{}
	var langs []string
	for _, t := range allTools() {
		for _, l := range t.langs {
			if !seen[l] {
				seen[l] = true
				langs = append(langs, l)
			}
		}
	}
	sort.Strings(langs)
	var out []toolRow
	for _, lang := range langs {
		format, lint, linters := p.chosenFor(lang)
		fs, ls := p.options(lang, false, format, project), p.options(lang, true, lint, project)
		if len(fs)+len(ls) == 0 {
			continue
		}
		r := toolRow{state: "language", id: languageID + lang, langs: lang, name: lang,
			latest: strings.Join(linters, ", "), source: marked(fs, format), path: marked(ls, lint)}
		for name := range format {
			r.version = name
		}
		out = append(out, r)
	}
	return out
}

// choiceFile is where a language's choice is written: the project's format.ini when it already
// names the language in that section (it wins over the user's), else the user's
func (p *page) choiceFile(section, lang string) string {
	p.f.mu.Lock()
	project := p.f.project
	p.f.mu.Unlock()
	if project != "" {
		c := &choices{formatter: map[string]string{}, linters: map[string][]string{}}
		readChoices(filepath.Join(project, ".flint", "format.ini"), c)
		_, f := c.formatter[lang]
		_, l := c.linters[lang]
		if (section == "formatters" && f) || (section == "linters" && l) {
			return filepath.Join(project, ".flint", "format.ini")
		}
	}
	return p.userFile()
}

// languageAction does "format-N" or "lint-N" for a language; false when the action is neither
func (p *page) languageAction(action, lang string) (bool, error) {
	languageMu.Lock() // a linter is added to the ones read here
	defer languageMu.Unlock()
	kind, num, ok := strings.Cut(action, "-")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n < 0 || (kind != "format" && kind != "lint") {
		return false, nil
	}
	p.f.mu.Lock()
	project := p.f.project
	p.f.mu.Unlock()
	format, lint, linters := p.chosenFor(lang)
	if kind == "format" {
		opts := p.options(lang, false, format, project)
		if n > len(opts) {
			return true, nil
		}
		file := p.choiceFile("formatters", lang)
		if n == 0 {
			p.defaultFormatter(lang, false)
			if file != p.userFile() {
				return true, writeChoice(file, "formatters", lang, "off")
			}
			return true, writeChoice(file, "formatters", lang, "")
		}
		if err := writeChoice(file, "formatters", lang, opts[n-1].name); err != nil {
			return true, err
		}
		p.defaultFormatter(lang, true)
		return true, nil
	}
	opts := p.options(lang, true, lint, project)
	if n > len(opts) {
		return true, nil
	}
	file := p.choiceFile("linters", lang)
	var names []string
	if n > 0 {
		name, had := opts[n-1].name, false
		for _, l := range linters {
			if l == name {
				had = true
			} else {
				names = append(names, l)
			}
		}
		if !had {
			names = append(names, name)
		}
	}
	value := strings.Join(names, ", ")
	if value == "" && file != p.userFile() {
		value = "off"
	}
	return true, writeChoice(file, "linters", lang, value)
}
