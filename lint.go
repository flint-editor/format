package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// span is a linter's position as flint counts it. Linters count columns in characters, flint in
// bytes; a missing or empty end becomes the character at the start, and everything is kept inside
// the text.
func span(text []byte, line, col, endLine, endCol int) flintext.Range {
	lines := bytes.Split(text, []byte{'\n'})
	clampLine := func(l int) int {
		if l < 1 {
			return 1
		}
		if l > len(lines) {
			return len(lines)
		}
		return l
	}
	byteCol := func(l, c int) int { // character column c of line l, as a byte column
		s := lines[l-1]
		off := 0
		for i := 1; i < c && off < len(s); i++ {
			_, n := utf8.DecodeRune(s[off:])
			off += n
		}
		return off + 1
	}
	line = clampLine(line)
	if col < 1 {
		col = 1
	}
	start := flintext.Pos{Line: line, Col: byteCol(line, col)}
	if endLine < line || (endLine == line && endCol <= col) {
		endLine, endCol = line, col+1
	}
	endLine = clampLine(endLine)
	end := flintext.Pos{Line: endLine, Col: byteCol(endLine, endCol)}
	return flintext.Range{Start: start, End: end}
}

func severity(word string) flintext.Severity {
	switch strings.ToLower(word) {
	case "error", "fatal", "2":
		return flintext.SevError
	case "info", "information", "note", "convention", "refactor":
		return flintext.SevInfo
	case "style", "hint":
		return flintext.SevHint
	}
	return flintext.SevWarning
}

// ruff check --output-format json
func parseRuff(out []byte, file string, text []byte) []flintext.Diagnostic {
	var items []struct {
		Code     string
		Message  string
		URL      string
		Location struct{ Row, Column int }
		End      struct{ Row, Column int } `json:"end_location"`
	}
	if json.Unmarshal(out, &items) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, it := range items {
		sev := flintext.SevWarning
		if it.Code == "" || strings.HasPrefix(it.Code, "E9") || it.Code == "invalid-syntax" {
			sev = flintext.SevError // a syntax error has no rule
		}
		ds = append(ds, flintext.Diagnostic{Range: span(text, it.Location.Row, it.Location.Column, it.End.Row, it.End.Column),
			Severity: sev, Message: it.Message, Code: it.Code, Href: it.URL})
	}
	return ds
}

// shellcheck -f json1
func parseShellcheck(out []byte, file string, text []byte) []flintext.Diagnostic {
	var res struct {
		Comments []struct {
			Line, EndLine, Column, EndColumn, Code int
			Level, Message                         string
		}
	}
	if json.Unmarshal(out, &res) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, c := range res.Comments {
		code := "SC" + strconv.Itoa(c.Code)
		ds = append(ds, flintext.Diagnostic{Range: span(text, c.Line, c.Column, c.EndLine, c.EndColumn), Severity: severity(c.Level),
			Message: c.Message, Code: code, Href: "https://www.shellcheck.net/wiki/" + code})
	}
	return ds
}

// eslint --format json
func parseEslint(out []byte, file string, text []byte) []flintext.Diagnostic {
	var res []struct {
		Messages []struct {
			RuleID                           *string `json:"ruleId"`
			Severity                         int
			Message                          string
			Line, Column, EndLine, EndColumn int
		}
	}
	if json.Unmarshal(out, &res) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, r := range res {
		for _, m := range r.Messages {
			d := flintext.Diagnostic{Range: span(text, m.Line, m.Column, m.EndLine, m.EndColumn), Severity: flintext.SevWarning, Message: m.Message}
			if m.Severity == 2 {
				d.Severity = flintext.SevError
			}
			if m.RuleID != nil {
				d.Code = *m.RuleID
			}
			ds = append(ds, d)
		}
	}
	return ds
}

// golangci-lint run, JSON: the whole package's issues, of which the file's are kept
func parseGolangci(out []byte, file string, text []byte) []flintext.Diagnostic {
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	var res struct {
		Issues []struct {
			FromLinter, Text string
			Pos              struct {
				Filename     string
				Line, Column int
			}
		}
	}
	if json.NewDecoder(bytes.NewReader(out)).Decode(&res) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, is := range res.Issues {
		name := is.Pos.Filename
		if !filepath.IsAbs(name) {
			name = filepath.Join(filepath.Dir(file), name)
		}
		if filepath.Clean(name) != filepath.Clean(file) && filepath.Base(name) != filepath.Base(file) {
			continue
		}
		ds = append(ds, flintext.Diagnostic{Range: span(text, is.Pos.Line, is.Pos.Column, 0, 0), Severity: flintext.SevWarning,
			Message: is.Text, Code: is.FromLinter})
	}
	return ds
}

// hadolint -f json
func parseHadolint(out []byte, file string, text []byte) []flintext.Diagnostic {
	var items []struct {
		Line, Column         int
		Code, Message, Level string
	}
	if json.Unmarshal(out, &items) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, it := range items {
		ds = append(ds, flintext.Diagnostic{Range: span(text, it.Line, it.Column, 0, 0), Severity: severity(it.Level), Message: it.Message, Code: it.Code})
	}
	return ds
}

// pylint --output-format=json (its columns start at 0)
func parsePylint(out []byte, file string, text []byte) []flintext.Diagnostic {
	var items []struct {
		Type, Message, Symbol string
		Line, Column          int
		EndLine, EndColumn    *int
	}
	if json.Unmarshal(out, &items) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, it := range items {
		el, ec := 0, 0
		if it.EndLine != nil && it.EndColumn != nil {
			el, ec = *it.EndLine, *it.EndColumn+1
		}
		ds = append(ds, flintext.Diagnostic{Range: span(text, it.Line, it.Column+1, el, ec), Severity: severity(it.Type), Message: it.Message, Code: it.Symbol})
	}
	return ds
}

// stylelint --formatter json
func parseStylelint(out []byte, file string, text []byte) []flintext.Diagnostic {
	var res []struct {
		Warnings []struct {
			Line, Column, EndLine, EndColumn int
			Rule, Severity, Text             string
		}
	}
	if json.Unmarshal(out, &res) != nil {
		return nil
	}
	var ds []flintext.Diagnostic
	for _, r := range res {
		for _, w := range r.Warnings {
			ds = append(ds, flintext.Diagnostic{Range: span(text, w.Line, w.Column, w.EndLine, w.EndColumn), Severity: severity(w.Severity),
				Message: strings.TrimSuffix(w.Text, " ("+w.Rule+")"), Code: w.Rule})
		}
	}
	return ds
}

var lineRe = regexp.MustCompile(`^[^:]*:(\d+):(\d+):\s*(?:\[(\w+)\]\s*)?(.+)$`)
var codeRe = regexp.MustCompile(`^([A-Z]+\d+)\s+(.*)$`)

// "NAME:LINE:COL: MESSAGE" lines (flake8, yamllint -f parsable): "[error] text" gives the
// severity, a leading "E501 " the code
func parseLines(out []byte, file string, text []byte) []flintext.Diagnostic {
	var ds []flintext.Diagnostic
	for _, l := range strings.Split(string(out), "\n") {
		m := lineRe.FindStringSubmatch(strings.TrimRight(l, "\r"))
		if m == nil {
			continue
		}
		line, _ := strconv.Atoi(m[1])
		col, _ := strconv.Atoi(m[2])
		d := flintext.Diagnostic{Range: span(text, line, col, 0, 0), Severity: flintext.SevWarning, Message: m[4]}
		if m[3] != "" {
			d.Severity = severity(m[3])
		}
		if c := codeRe.FindStringSubmatch(d.Message); c != nil {
			d.Code, d.Message = c[1], c[2]
		}
		ds = append(ds, d)
	}
	return ds
}
