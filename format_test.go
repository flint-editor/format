package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

func apply(old []byte, e flintext.TextEdit) string {
	lines := strings.SplitAfter(string(old), "\n")
	off := func(p flintext.Pos) int {
		n := 0
		for i := 0; i < p.Line-1; i++ {
			n += len(lines[i])
		}
		return n + p.Col - 1
	}
	return string(old[:off(e.Range.Start)]) + e.Text + string(old[off(e.Range.End):])
}

func TestReplacementIsTheChangedLines(t *testing.T) {
	cases := []struct{ old, new string }{
		{"a\nb\nc\n", "a\nB\nc\n"},
		{"a\nb\nc\n", "a\nc\n"},
		{"a\nc\n", "a\nb\nc\n"},
		{"a\nb", "a\nb\n"},
		{"a\nb\n", "a\nb"},
		{"", "x\n"},
		{"x\n", ""},
		{"same\nx  \nsame\n", "same\nx\nsame\n"},
		{"a\na\na\n", "a\na\n"},
		{"func f(){\nreturn\n}\n", "func f() {\n\treturn\n}\n"},
	}
	for _, c := range cases {
		e, ok := replacement([]byte(c.old), []byte(c.new))
		if !ok {
			t.Fatalf("%q -> %q: no edit", c.old, c.new)
		}
		if got := apply([]byte(c.old), e); got != c.new {
			t.Errorf("%q -> %q: the edit gives %q", c.old, c.new, got)
		}
	}
	if _, ok := replacement([]byte("a\n"), []byte("a\n")); ok {
		t.Error("equal texts gave an edit")
	}
	e, _ := replacement([]byte("a\nb\nc\nd\n"), []byte("a\nb\nC\nd\n"))
	if e.Range.Start != (flintext.Pos{Line: 3, Col: 1}) || e.Range.End != (flintext.Pos{Line: 4, Col: 1}) || e.Text != "C\n" {
		t.Errorf("not the one changed line: %+v", e)
	}
}

func TestChoicesTheProjectWins(t *testing.T) {
	state, project := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(state, "format.ini"), []byte("# mine\n[formatters]\nGo = gofumpt\nPython = black\n[linters]\nPython = ruff, pylint\nShell = shellcheck\n"), 0o644)
	os.MkdirAll(filepath.Join(project, ".flint"), 0o755)
	os.WriteFile(filepath.Join(project, ".flint", "format.ini"), []byte("[formatters]\nGo = gofmt\nPython = off\n[linters]\nShell = off\n"), 0o644)
	c := loadChoices(state, project)
	if f := c.formatterFor("Go"); f == nil || f.name != "gofmt" {
		t.Errorf("Go: %v", f)
	}
	if f := c.formatterFor("Python"); f != nil {
		t.Errorf("Python is off in the project: %v", f.name)
	}
	if l := c.lintersFor("Python"); len(l) != 2 || l[0].name != "ruff" || l[1].name != "pylint" {
		t.Errorf("Python linters: %v", l)
	}
	if l := c.lintersFor("Shell"); len(l) != 0 {
		t.Errorf("Shell linters are off in the project: %v", l)
	}
}

func TestChoicesNameOnlyKnownToolsForTheirLanguages(t *testing.T) {
	state := t.TempDir()
	os.WriteFile(filepath.Join(state, "format.ini"), []byte("[formatters]\nGo = rm -rf /\nRust = gofmt\nShell = shellcheck\n[linters]\nGo = gofmt, curl\n"), 0o644)
	c := loadChoices(state, "")
	for _, lang := range []string{"Go", "Rust", "Shell"} {
		if f := c.formatterFor(lang); f != nil {
			t.Errorf("%s: %s is not a formatter for it", lang, f.name)
		}
	}
	if l := c.lintersFor("Go"); len(l) != 0 {
		t.Errorf("Go linters: %v", l)
	}
}

func TestWriteChoiceKeepsTheRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "format.ini")
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(writeChoice(path, "formatters", "Go", "gofmt"))
	must(writeChoice(path, "linters", "Shell", "shellcheck"))
	must(writeChoice(path, "formatters", "Python", "ruff"))
	must(writeChoice(path, "formatters", "Go", "gofumpt"))
	data, _ := os.ReadFile(path)
	if want := "[formatters]\nGo = gofumpt\nPython = ruff\n\n[linters]\nShell = shellcheck\n"; string(data) != want {
		t.Errorf("got %q", data)
	}
	os.WriteFile(path, []byte("# note\n[formatters]\n# why\nGo = gofmt\n\n[linters]\nShell = shellcheck\n"), 0o644)
	must(writeChoice(path, "formatters", "Go", ""))
	must(writeChoice(path, "linters", "Go", "golangci-lint"))
	data, _ = os.ReadFile(path)
	if want := "# note\n[formatters]\n# why\n\n[linters]\nShell = shellcheck\nGo = golangci-lint\n"; string(data) != want {
		t.Errorf("got %q", data)
	}
}

func TestFindPrefersTheProjectsOwnTool(t *testing.T) {
	project, state := t.TempDir(), t.TempDir()
	pkg := filepath.Join(project, "web", "src")
	os.MkdirAll(pkg, 0o755)
	root := filepath.Join(project, "node_modules", ".bin")
	near := filepath.Join(project, "web", "node_modules", ".bin")
	os.MkdirAll(root, 0o755)
	os.MkdirAll(near, 0o755)
	os.WriteFile(filepath.Join(root, "prettier"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(near, "prettier"), []byte("#!/bin/sh\n"), 0o755)
	p, from := find(toolNamed("prettier"), filepath.Join(pkg, "a.ts"), project, state)
	if p != filepath.Join(near, "prettier") || from != fromProject {
		t.Errorf("got %s from %s", p, from)
	}
	p, _ = find(toolNamed("prettier"), filepath.Join(project, "b.ts"), project, state)
	if p != filepath.Join(root, "prettier") {
		t.Errorf("got %s", p)
	}
	bin := filepath.Join(state, "tools", "stylua", "2.0.0", "stylua")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	os.WriteFile(bin, []byte("x"), 0o755)
	os.WriteFile(filepath.Join(state, "installed.ini"), []byte("stylua = "+bin+"\n"), 0o644)
	t.Setenv("PATH", t.TempDir())
	if p, from := find(toolNamed("stylua"), filepath.Join(project, "a.lua"), project, state); p != bin || from != fromInstalled {
		t.Errorf("got %s from %s", p, from)
	}
	if p, _ := find(toolNamed("shfmt"), filepath.Join(project, "a.sh"), project, state); p != "" {
		t.Errorf("shfmt is nowhere, got %s", p)
	}
}

func TestEveryToolIsInTheRunListAndEveryLanguageInTheManifest(t *testing.T) {
	data, err := os.ReadFile("extension.ini")
	if err != nil {
		t.Fatal(err)
	}
	var run, format, on string
	for _, l := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(l, "run = "); ok {
			run = " " + v + " "
		}
		if v, ok := strings.CutPrefix(l, "format = "); ok {
			format = " " + v + " "
		}
		if v, ok := strings.CutPrefix(l, "on = "); ok {
			on = " " + v + " "
		}
	}
	for _, tl := range tools {
		if !strings.Contains(run, " "+tl.program()+" ") {
			t.Errorf("%s: %s is not in the manifest's run list, so flint would not start it", tl.name, tl.program())
		}
		if tl.format == nil && tl.lint == nil {
			t.Errorf("%s neither formats nor lints", tl.name)
		}
		if tl.lint != nil && tl.parse == nil {
			t.Errorf("%s lints with nothing to read its output", tl.name)
		}
		for _, lang := range tl.langs {
			if !strings.Contains(on, " lang:"+strings.ReplaceAll(lang, " ", "_")+" ") {
				t.Errorf("%s: the manifest does not start the extension for %s", tl.name, lang)
			}
			if tl.format != nil && langFiles[lang] == nil {
				t.Errorf("%s formats %s, which has no files in langFiles", tl.name, lang)
			}
		}
	}
	for lang, files := range langFiles {
		for _, f := range files {
			if !strings.Contains(format, " "+f+" ") {
				t.Errorf("%s: %s is not among the manifest's format patterns", lang, f)
			}
		}
	}
}

func TestLinterOutputs(t *testing.T) {
	text := []byte("#!/bin/sh\necho $1\nñ = 1; x\n")
	sc := parseShellcheck([]byte(`{"comments":[{"file":"-","line":2,"endLine":2,"column":6,"endColumn":8,"level":"info","code":2086,"message":"Double quote to prevent globbing and word splitting.","fix":null}]}`), "/p/a.sh", text)
	if len(sc) != 1 || sc[0].Code != "SC2086" || sc[0].Severity != flintext.SevInfo ||
		sc[0].Range != (flintext.Range{Start: flintext.Pos{Line: 2, Col: 6}, End: flintext.Pos{Line: 2, Col: 8}}) {
		t.Errorf("shellcheck: %+v", sc)
	}
	es := parseEslint([]byte(`[{"filePath":"/p/a.js","messages":[{"ruleId":"no-unused-vars","severity":2,"message":"'x' is defined but never used.","line":3,"column":8,"endLine":3,"endColumn":9},{"ruleId":null,"severity":1,"message":"odd","line":1,"column":1}]}]`), "/p/a.js", text)
	if len(es) != 2 || es[0].Code != "no-unused-vars" || es[0].Severity != flintext.SevError || es[1].Code != "" || es[1].Severity != flintext.SevWarning {
		t.Fatalf("eslint: %+v", es)
	}
	// column 8 in characters is byte 9: ñ is two bytes
	if es[0].Range != (flintext.Range{Start: flintext.Pos{Line: 3, Col: 9}, End: flintext.Pos{Line: 3, Col: 10}}) {
		t.Errorf("eslint range: %+v", es[0].Range)
	}
	rf := parseRuff([]byte(`[{"code":"F401","message":"`+"`os`"+` imported but unused","url":"https://docs.astral.sh/ruff/rules/unused-import","location":{"row":1,"column":8},"end_location":{"row":1,"column":10}}]`), "/p/a.py", []byte("import os\n"))
	if len(rf) != 1 || rf[0].Code != "F401" || rf[0].Href == "" || rf[0].Range.End.Col != 10 {
		t.Errorf("ruff: %+v", rf)
	}
	gl := parseGolangci([]byte(`{"Issues":[{"FromLinter":"errcheck","Text":"Error return value is not checked","Pos":{"Filename":"/p/a.go","Line":2,"Column":3}},{"FromLinter":"unused","Text":"other file","Pos":{"Filename":"/p/b.go","Line":1,"Column":1}}],"Report":{}}`), "/p/a.go", text)
	if len(gl) != 1 || gl[0].Code != "errcheck" {
		t.Errorf("golangci-lint: %+v", gl)
	}
	ln := parseLines([]byte("a.py:2:5: E501 line too long\nstdin:3:1: [error] trailing spaces (trailing-spaces)\nnoise\n"), "/p/a.py", text)
	if len(ln) != 2 || ln[0].Code != "E501" || ln[0].Message != "line too long" || ln[1].Severity != flintext.SevError {
		t.Errorf("lines: %+v", ln)
	}
	if parseRuff([]byte("error: boom"), "/p/a.py", text) != nil {
		t.Error("ruff: text that is not its JSON gave problems")
	}
	// a position past the text stays inside it
	r := span([]byte("ab\n"), 9, 9, 0, 0)
	if r.Start.Line != 2 || r.Start.Col != 1 {
		t.Errorf("span past the end: %+v", r)
	}
}
