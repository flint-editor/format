package main

import (
	"sync"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// A tool is a command-line formatter, linter or both. A formatter reads the file's text on its
// standard input and writes the formatted text to its standard output; a linter reads it the same
// way (or the saved file, onDisk) and its output is read by parse.
type tool struct {
	name   string // as format.ini and the page name it
	bin    string // the program, when it is not the name
	pkg    string // its mason-registry package, "" when it has none
	desc   string
	langs  []string // flint's language names
	format []string // arguments that format; {file} is the file's path
	lint   []string // arguments that lint
	parse  func(out []byte, file string, text []byte) []flintext.Diagnostic
	onDisk bool // the linter reads the project's files, not standard input
	extra  bool // from a registry of the user's (registries.go): never looked for on the PATH
}

func (t *tool) program() string {
	if t.bin != "" {
		return t.bin
	}
	return t.name
}

var web = []string{"JavaScript", "TypeScript"}

// tools is every tool the extension knows. Each program is named in extension.ini's run list:
// flint starts nothing else for the extension.
var tools = []*tool{
	{name: "gofmt", desc: "Go's own formatter", langs: []string{"Go"}, format: []string{}},
	{name: "gofumpt", pkg: "gofumpt", desc: "A stricter gofmt", langs: []string{"Go"}, format: []string{}},
	{name: "goimports", pkg: "goimports", desc: "gofmt that also fixes imports", langs: []string{"Go"}, format: []string{}},
	{name: "prettier", pkg: "prettier", desc: "An opinionated code formatter",
		langs:  []string{"JavaScript", "TypeScript", "JSON", "CSS", "HTML", "Markdown", "YAML", "GraphQL"},
		format: []string{"--stdin-filepath", "{file}"}},
	{name: "biome", pkg: "biome", desc: "A fast formatter for web projects",
		langs: []string{"JavaScript", "TypeScript", "JSON", "CSS"}, format: []string{"format", "--stdin-file-path={file}"}},
	{name: "ruff", pkg: "ruff", desc: "A fast Python linter and formatter", langs: []string{"Python"},
		format: []string{"format", "--stdin-filename", "{file}", "-"},
		lint:   []string{"check", "--output-format", "json", "--no-cache", "--stdin-filename", "{file}", "-"}, parse: parseRuff},
	{name: "black", pkg: "black", desc: "The uncompromising Python formatter", langs: []string{"Python"},
		format: []string{"-q", "--stdin-filename", "{file}", "-"}},
	{name: "rustfmt", desc: "Rust's own formatter", langs: []string{"Rust"}, format: []string{"--emit", "stdout", "--edition", "2021"}},
	{name: "shfmt", pkg: "shfmt", desc: "A shell script formatter", langs: []string{"Shell"}, format: []string{"-filename", "{file}"}},
	{name: "stylua", pkg: "stylua", desc: "A Lua formatter", langs: []string{"Lua"}, format: []string{"--stdin-filepath", "{file}", "-"}},
	{name: "clang-format", pkg: "clang-format", desc: "Formats C and C++", langs: []string{"C", "C++"},
		format: []string{"--assume-filename={file}"}},
	{name: "taplo", pkg: "taplo", desc: "A TOML formatter", langs: []string{"TOML"}, format: []string{"format", "-"}},
	{name: "zig-fmt", bin: "zig", desc: "Zig's own formatter", langs: []string{"Zig"}, format: []string{"fmt", "--stdin"}},
	{name: "terraform-fmt", bin: "terraform", desc: "Terraform's own formatter", langs: []string{"HCL"}, format: []string{"fmt", "-"}},
	{name: "yamlfmt", pkg: "yamlfmt", desc: "A YAML formatter", langs: []string{"YAML"}, format: []string{"-in"}},

	{name: "shellcheck", pkg: "shellcheck", desc: "Finds bugs in shell scripts", langs: []string{"Shell"},
		lint: []string{"-f", "json1", "-"}, parse: parseShellcheck},
	{name: "eslint", desc: "Finds problems in JavaScript and TypeScript", langs: web,
		lint: []string{"--format", "json", "--stdin", "--stdin-filename", "{file}"}, parse: parseEslint},
	{name: "eslint_d", pkg: "eslint_d", desc: "eslint, kept running for speed", langs: web,
		lint: []string{"--format", "json", "--stdin", "--stdin-filename", "{file}"}, parse: parseEslint},
	{name: "golangci-lint", pkg: "golangci-lint", desc: "Runs Go linters together", langs: []string{"Go"},
		lint:  []string{"run", "--output.json.path=stdout", "--output.text.path=stderr", "--show-stats=false", "--path-mode=abs", "{dir}"},
		parse: parseGolangci, onDisk: true},
	{name: "hadolint", pkg: "hadolint", desc: "A Dockerfile linter", langs: []string{"Dockerfile"},
		lint: []string{"-f", "json", "-"}, parse: parseHadolint},
	{name: "yamllint", pkg: "yamllint", desc: "A YAML linter", langs: []string{"YAML"},
		lint: []string{"-f", "parsable", "-"}, parse: parseLines},
	{name: "pylint", pkg: "pylint", desc: "A Python linter", langs: []string{"Python"},
		lint: []string{"--output-format=json", "--from-stdin", "{file}"}, parse: parsePylint},
	{name: "flake8", pkg: "flake8", desc: "A Python style checker", langs: []string{"Python"},
		lint: []string{"--stdin-display-name", "{file}", "-"}, parse: parseLines},
	{name: "stylelint", pkg: "stylelint", desc: "A CSS linter", langs: []string{"CSS"},
		lint: []string{"--formatter", "json", "--stdin", "--stdin-filename", "{file}"}, parse: parseStylelint},
}

// extra is the tools the user's registries add (registries.go), after the ones above.
var (
	extraMu sync.Mutex
	extra   []*tool
)

// allTools is every tool: the ones above, then the user's registries'.
func allTools() []*tool {
	extraMu.Lock()
	defer extraMu.Unlock()
	return append(append([]*tool{}, tools...), extra...)
}

func toolNamed(name string) *tool {
	for _, t := range allTools() {
		if t.name == name {
			return t
		}
	}
	return nil
}

func (t *tool) formats() bool { return t.format != nil }
func (t *tool) lints() bool   { return t.lint != nil }

// kind is what the page calls the tool
func (t *tool) kind() string {
	switch {
	case t.formats() && t.lints():
		return "Formatter and linter"
	case t.formats():
		return "Formatter"
	}
	return "Linter"
}

func (t *tool) speaks(lang string) bool {
	for _, l := range t.langs {
		if l == lang {
			return true
		}
	}
	return false
}

// langFiles is each language's files as extension.ini's [provides] format writes them: what the
// extension narrows its format patterns to (a subset of the manifest's, each written as there).
var langFiles = map[string][]string{
	"Go": {"*.go"}, "Rust": {"*.rs"}, "TypeScript": {"*.ts", "*.tsx", "*.mts", "*.cts"},
	"JavaScript": {"*.js", "*.mjs", "*.cjs", "*.jsx"}, "Python": {"*.py", "*.pyi"}, "C": {"*.c", "*.h"},
	"C++": {"*.cc", "*.cpp", "*.cxx", "*.hpp", "*.hh", "*.hxx"}, "Zig": {"*.zig", "*.zon"}, "Lua": {"*.lua"},
	"Shell": {"*.sh", "*.bash", "*.zsh", "*.ksh"}, "HCL": {"*.tf", "*.tfvars", "*.hcl"}, "YAML": {"*.yaml", "*.yml"},
	"JSON": {"*.json", "*.jsonc", "*.json5"}, "HTML": {"*.html", "*.htm", "*.vue", "*.svelte"},
	"CSS": {"*.css", "*.scss", "*.sass", "*.less"}, "Markdown": {"*.md", "*.markdown", "*.mdx"}, "TOML": {"*.toml"},
	"GraphQL": {"*.graphql", "*.gql"},
}
