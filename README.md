# Formatters & Linters

A [flint](https://github.com/flint-editor) extension that formats files and reports problems with
command-line tools, with no language server.

- **Formatters**: gofmt, gofumpt, goimports, prettier, biome, ruff, black, rustfmt, shfmt, stylua,
  clang-format, taplo, zig fmt, terraform fmt, yamlfmt.
- **Linters**: shellcheck, eslint, eslint_d, ruff, golangci-lint, hadolint, yamllint, pylint,
  flake8, stylelint.

A formatter answers **Format Document** and format on save. A linter runs when a file is opened
and when it is saved; its findings go to Problems.

## Choosing tools

**View Formatters and Linters** lists the tools found in the project (`node_modules/.bin`,
`.venv/bin`), installed by the extension, or on your PATH. **Use** puts one to work; Browse
installs one from [mason-registry](https://github.com/mason-org/mason-registry) into flint's
home's folder of tools, `~/.flint/tools` (shared by every project; what an earlier version put in
the extension's state folder moves there once). Nothing is formatted or linted until a tool is chosen, so installing the
extension changes nothing by itself.

Over the tools the page has a **By language** table: a row for each language a tool here can format
or lint, with a menu for its formatter and one for its linters. A formatter replaces the one
before; a linter is added, or taken out when it is already in; None clears. The choice is written
to your `format.ini`, or to the project's `.flint/format.ini` when that file already names the
language.

The choices are in `format.ini` in the extension's state folder; a project overrides them in
`.flint/format.ini`:

```ini
[formatters]
Go = gofumpt
TypeScript = prettier
[linters]
Shell = shellcheck
Python = ruff, pylint
```

A value names a tool from the lists above (`off` for none). A project's file picks among the
tools; it cannot name a command of its own.

## Registries

The page's Registries tab adds registries besides mason-registry: an https URL, or a folder or
file inside the project, holding a `registry.json` in mason-registry's format. Yours win over
mason-registry. A package for a tool this extension does not know says how to run it:

```json
{"name": "acmefmt", "languages": ["Go"], "categories": ["Formatter"],
 "source": {"id": "pkg:github/acme/acmefmt@v1.2.0", "asset": []}, "bin": {"acmefmt": "acmefmt"},
 "flint": {"format": ["--stdin", "{file}"], "lint": ["check", "-"], "output": "lines"}}
```

`format` and `lint` are the arguments (`{file}` is the file's path; the text is on standard input
and a formatter's result on standard output). `output` is how the linter's output reads: `lines`
(`FILE:LINE:COL: MESSAGE`) or the JSON of `eslint`, `ruff`, `shellcheck`, `golangci-lint`,
`hadolint`, `pylint` or `stylelint`. What a registry installs runs on your machine: add only
registries you trust.

## Limits

- The sandbox lets the extension read the project and its own folder: a tool's configuration in
  your home folder is not read, and a registry folder must be inside the project.
- A tool on the PATH is started only when it is one of those listed above.
- Linters run on open and on save, not while typing.

## Development

`go test ./...` runs the unit tests. `tests/run.py FLINT` runs the extension in a headless flint
(gofmt and shellcheck must be installed for their tests; the page tests need a flint with the
Formatters & Linters page).
