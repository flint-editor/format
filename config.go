package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The choices: which formatter and which linters each language uses. Two files, both optional,
// the project's winning language by language:
//
//	STATE/format.ini           for every project (the Formatters & Linters page writes it)
//	PROJECT/.flint/format.ini  for one project
//
//	[formatters]
//	Go = gofumpt
//	TypeScript = prettier
//	[linters]
//	Shell = shellcheck
//	Python = ruff, pylint
//
// A value names tools the extension knows (tools.go): a file can pick among them, not name a
// command of its own, so a project's file starts nothing its author chose. "off" (or "-") is no
// tool, which a project uses to switch off what the user's file sets.
type choices struct {
	formatter map[string]string
	linters   map[string][]string
}

func readChoices(path string, into *choices) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			section = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch section {
		case "formatters":
			into.formatter[key] = value
		case "linters":
			var names []string
			for _, n := range strings.Split(value, ",") {
				if n = strings.TrimSpace(n); n != "" {
					names = append(names, n)
				}
			}
			into.linters[key] = names
		}
	}
}

func loadChoices(state, project string) *choices {
	c := &choices{formatter: map[string]string{}, linters: map[string][]string{}}
	if state != "" {
		readChoices(filepath.Join(state, "format.ini"), c)
	}
	if project != "" {
		readChoices(filepath.Join(project, ".flint", "format.ini"), c)
	}
	return c
}

var choiceMu sync.Mutex

func off(name string) bool { return name == "" || name == "off" || name == "-" }

// formatterFor is the tool that formats lang, nil for none (or one that does not format it).
func (c *choices) formatterFor(lang string) *tool {
	t := toolNamed(c.formatter[lang])
	if t == nil || t.format == nil || !t.speaks(lang) {
		return nil
	}
	return t
}

func (c *choices) lintersFor(lang string) []*tool {
	var out []*tool
	for _, n := range c.linters[lang] {
		if t := toolNamed(n); t != nil && t.lint != nil && t.speaks(lang) {
			out = append(out, t)
		}
	}
	return out
}

// writeChoice sets or removes one key of a section in a format.ini, keeping the rest of the file
// (its comments too) as it is; value "" removes the key.
func writeChoice(path, section, key, value string) error {
	choiceMu.Lock() // the page's actions run each on their own: one write at a time
	defer choiceMu.Unlock()
	data, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	in, at, end := false, -1, -1 // in the section; the key's line; the section's last line
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") {
			in = strings.TrimSpace(strings.Trim(line, "[]")) == section
			if in {
				end = i
			}
			continue
		}
		if !in {
			continue
		}
		if line != "" {
			end = i
		}
		if k, _, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			at = i
		}
	}
	entry := key + " = " + value
	switch {
	case at >= 0 && value == "":
		lines = append(lines[:at], lines[at+1:]...)
	case at >= 0:
		lines[at] = entry
	case value == "":
		return nil
	case end >= 0:
		lines = append(lines[:end+1], append([]string{entry}, lines[end+1:]...)...)
	default:
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "["+section+"]", entry)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
