// flint-editor/format: formatting and linting with command-line tools, with no language server.
// A formatter answers flint's format requests (Format Document, format on save) for the languages
// format.ini names one for; linters run when a file is opened or saved and their findings go to
// flint's Problems. tools.go lists the tools, config.go the file that chooses among them.
package main

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

type document struct{ lang, path string }

type formatExt struct {
	ext     *flintext.Ext
	state   string
	mu      sync.Mutex // project, docs, sent, told: the lint worker reads them too
	project string
	docs    map[flintext.Doc]document
	sent    map[flintext.Doc]bool // documents whose diagnostics were set
	told    map[string]bool       // complaints already toasted, one per tool and text
	queue   chan flintext.Doc
	waiting map[flintext.Doc]bool // documents already in the queue
	page    *page
}

func (f *formatExt) Ready(ext *flintext.Ext, project string) {
	f.ext = ext
	moveToShared(f.state)
	f.mu.Lock()
	f.project = project
	f.mu.Unlock()
	f.narrow()
	go f.lintWorker()
	f.page = &page{f: f, src: &sources{mason: &registry{}}, client: &http.Client{Timeout: 5 * time.Minute},
		wake: make(chan struct{}, 1), busy: map[string]bool{}, failed: map[string]string{}}
	f.page.start()
}

func (f *formatExt) choices() *choices {
	f.mu.Lock()
	project := f.project
	f.mu.Unlock()
	return loadChoices(f.state, project)
}

// narrow tells flint which files this extension formats: those of the languages a formatter is
// chosen for and found. The rest stay with their language server, so installing this extension
// changes nothing until a formatter is chosen.
func (f *formatExt) narrow() {
	if !f.ext.Has(flintext.FeatureProviderScope) {
		return
	}
	c := f.choices()
	f.mu.Lock()
	project := f.project
	f.mu.Unlock()
	var patterns []string
	for lang, files := range langFiles {
		if t := c.formatterFor(lang); t != nil {
			if p, _ := find(t, "", project, f.state); p != "" {
				patterns = append(patterns, files...)
			}
		}
	}
	if err := f.ext.Provides("format", patterns...); err != nil {
		f.ext.Logf("provides format: %v", err)
	}
}

func (f *formatExt) doc(d flintext.Doc) (document, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.docs[d]
	return info, f.project, ok
}

// complain toasts a tool's failure once per text, and logs it every time.
func (f *formatExt) complain(t *tool, text string) {
	f.ext.Logf("%s: %s", t.name, text)
	key := t.name + "\x00" + text
	f.mu.Lock()
	seen := f.told[key]
	f.told[key] = true
	f.mu.Unlock()
	if !seen {
		f.ext.Toast(t.name + ": " + text)
	}
}

// Format answers a format request: the chosen formatter's output as one edit, or no edit when
// there is no formatter, the text is already formatted, or the tool refused it (a syntax error).
func (f *formatExt) Format(ext *flintext.Ext, req flintext.FormatRequest) (edit flintext.WorkspaceEdit) {
	info, project, ok := f.doc(req.Doc)
	if !ok || info.path == "" {
		return
	}
	t := f.choices().formatterFor(info.lang)
	if t == nil {
		return
	}
	program, _ := find(t, info.path, project, f.state)
	if program == "" {
		f.complain(t, "not found: install it from Formatters & Linters, or add it to the project")
		return
	}
	text, version, err := ext.Text(req.Doc)
	if err != nil || version != req.Version {
		return // the text moved on: flint drops a stale edit anyway
	}
	out, errOut, code, err := start(context.Background(), formatLimit, program, t.format, info.path, text)
	if err != nil {
		f.complain(t, err.Error())
		return
	}
	if code != 0 {
		msg := complaint(errOut)
		if msg == "" {
			msg = "could not format this file"
		}
		f.complain(t, msg)
		return
	}
	if len(out) == 0 && len(text) > 0 {
		return // a tool that printed nothing did not format: never empty a file
	}
	if e, changed := replacement(text, out); changed {
		edit.AddDoc(req.Doc, version, e)
	}
	return
}

// lint queues a document for the lint worker (once, however often it is asked).
func (f *formatExt) lint(d flintext.Doc) {
	f.mu.Lock()
	if f.waiting[d] {
		f.mu.Unlock()
		return
	}
	f.waiting[d] = true
	f.mu.Unlock()
	f.queue <- d
}

func (f *formatExt) lintWorker() {
	for d := range f.queue {
		f.mu.Lock()
		delete(f.waiting, d)
		f.mu.Unlock()
		f.lintNow(d)
	}
}

// lintNow runs the language's linters over the document's text and replaces its problems.
func (f *formatExt) lintNow(d flintext.Doc) {
	info, project, ok := f.doc(d)
	if !ok || info.path == "" || !f.ext.Has(flintext.FeatureFileDiagnostics) {
		return
	}
	linters := f.choices().lintersFor(info.lang)
	f.mu.Lock()
	had := f.sent[d]
	f.mu.Unlock()
	if len(linters) == 0 && !had {
		return
	}
	text, version, err := f.ext.Text(d)
	if err != nil {
		return
	}
	ds := []flintext.Diagnostic{}
	for _, t := range linters {
		program, _ := find(t, info.path, project, f.state)
		if program == "" {
			f.complain(t, "not found: install it from Formatters & Linters, or add it to the project")
			continue
		}
		limit := lintLimit
		if t.onDisk {
			limit = diskLimit
		}
		out, errOut, code, err := start(context.Background(), limit, program, t.lint, info.path, text)
		if err != nil {
			f.complain(t, err.Error())
			continue
		}
		found := t.parse(out, info.path, text)
		if found == nil && code != 0 && len(errOut) > 0 {
			f.complain(t, complaint(errOut)) // it failed rather than found something
			continue
		}
		for i := range found {
			if found[i].Source == "" {
				found[i].Source = t.name
			}
		}
		ds = append(ds, found...)
	}
	if len(ds) > 2000 {
		ds = ds[:2000] // flint's limit for one file
	}
	if err := f.ext.FileDiagnostics(flintext.Target{Doc: d}, version, ds); err != nil {
		f.ext.Logf("file-diagnostics: %v", err) // stale: the next save lints again
		return
	}
	f.mu.Lock()
	f.sent[d] = len(ds) > 0
	f.mu.Unlock()
}

func (f *formatExt) Event(ext *flintext.Ext, ev flintext.Event) {
	if f.page != nil && f.page.event(ev) {
		return
	}
	switch ev.Name {
	case "opened": // DOC VERSION LANG PATH
		if len(ev.Args) < 3 {
			return
		}
		d, ok := parseDoc(ev.Args[0])
		if !ok {
			return
		}
		info := document{lang: strings.ReplaceAll(ev.Args[2], "_", " ")}
		if len(ev.Args) > 3 {
			info.path = ev.Args[3]
		}
		f.mu.Lock()
		f.docs[d] = info
		f.mu.Unlock()
		f.lint(d)
	case "saved":
		if len(ev.Args) > 0 {
			if d, ok := parseDoc(ev.Args[0]); ok {
				f.lint(d)
			}
		}
	case "closed":
		if len(ev.Args) > 0 {
			if d, ok := parseDoc(ev.Args[0]); ok {
				f.mu.Lock()
				delete(f.docs, d)
				delete(f.sent, d)
				f.mu.Unlock()
			}
		}
	case "project":
		f.mu.Lock()
		f.project = ""
		if len(ev.Args) > 0 {
			f.project = ev.Args[len(ev.Args)-1]
		}
		f.mu.Unlock()
		f.narrow()
		if f.page != nil {
			f.page.changed()
		}
	}
}

func parseDoc(s string) (flintext.Doc, bool) {
	var n int64
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return flintext.Doc(n), true
}

// reload reads the choices again: what is formatted here, and every open document's problems.
func (f *formatExt) reload() {
	f.narrow()
	f.mu.Lock()
	var all []flintext.Doc
	for d := range f.docs {
		all = append(all, d)
	}
	f.mu.Unlock()
	for _, d := range all {
		go f.lint(d)
	}
}

func (f *formatExt) Run(ext *flintext.Ext, command string, doc flintext.Doc) {
	switch command {
	case "format.lint":
		if doc != 0 {
			go f.lint(doc)
		}
	case "format.reload":
		f.reload()
		if f.page != nil {
			go func() {
				f.page.src.reload(f.state, f.page.client)
				f.page.changed()
			}()
		}
	}
}

func main() {
	f := &formatExt{state: os.Getenv("FLINT_STATE"), docs: map[flintext.Doc]document{}, sent: map[flintext.Doc]bool{},
		told: map[string]bool{}, queue: make(chan flintext.Doc, 64), waiting: map[flintext.Doc]bool{}}
	features := []string{flintext.FeatureFormat, flintext.FeatureFileDiagnostics, flintext.FeatureProviderScope, flintext.FeatureProgress,
		featureCodeTools, featureProviderDefault, featureCodeToolLanguages}
	if err := flintext.RunWith(features, f); err != nil {
		os.Exit(1)
	}
}
