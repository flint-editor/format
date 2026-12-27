package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var fixtureTime = time.Now()

func fixture(t *testing.T) *registry {
	data, err := os.ReadFile("tests/data/mason-registry.json")
	if err != nil {
		t.Fatal(err)
	}
	pkgs, err := decodeRegistry(data)
	if err != nil {
		t.Fatal(err)
	}
	r := &registry{}
	r.set(pkgs, fixtureTime)
	return r
}

// every tool that names a package has one in the registry, and a plan that leaves no template
// unfilled (the entries are the real registry's, as it stood when the fixture was made)
func TestEveryPackagedToolCanBePlanned(t *testing.T) {
	r := fixture(t)
	state := t.TempDir()
	for _, tl := range tools {
		if tl.pkg == "" {
			continue
		}
		pkg := r.named(tl.pkg)
		if pkg == nil {
			t.Errorf("%s: the registry has no %s", tl.name, tl.pkg)
			continue
		}
		pl, err := planInstall(state, pkg, tl.program())
		if err != nil {
			t.Errorf("%s: %v", tl.name, err)
			continue
		}
		for _, s := range append([]string{pl.url, pl.file, pl.binRel}, pl.command...) {
			if strings.Contains(s, "{{") {
				t.Errorf("%s: a template is left in %q", tl.name, s)
			}
		}
		if !strings.HasPrefix(pl.dir, filepath.Join(state, "tools", pkg.Name)) {
			t.Errorf("%s installs into %s", tl.name, pl.dir)
		}
	}
}

func TestPlansKnowSubpackagesAndVersionFilters(t *testing.T) {
	r := fixture(t)
	pl, err := planInstall(t.TempDir(), r.named("goimports"), "goimports")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pl.command, " "); !strings.HasPrefix(got, "go install golang.org/x/tools/cmd/goimports@v") {
		t.Errorf("goimports: %s", got)
	}
	if got := templ(`x_{{ version | strip_prefix "v" }}_y-{{version}}`, "v1.2.3", masonAsset{}); got != "x_1.2.3_y-v1.2.3" {
		t.Errorf("filters: %s", got)
	}
	pl, err = planInstall(t.TempDir(), r.named("golangci-lint"), "golangci-lint")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pl.url, "/golangci-lint-v") || !strings.Contains(pl.url, "/releases/download/v") {
		t.Errorf("golangci-lint's file is named without the v: %s", pl.url)
	}
}

func TestAUsersRegistryAddsToolsAndWins(t *testing.T) {
	state, dir := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(dir, "registry.json"), []byte(`[
 {"name": "acmefmt", "description": "Acme's formatter", "languages": ["Go"], "categories": ["Formatter"],
  "source": {"id": "pkg:golang/example.com/acme/fmt@v1.2.0"}, "bin": {"acmefmt": "golang:acmefmt"},
  "flint": {"format": ["--stdin", "{file}"], "lint": ["check", "-"], "output": "lines"}},
 {"name": "norule", "languages": ["Go"], "categories": ["Linter"], "source": {"id": "pkg:golang/example.com/x@v1"}, "bin": {"norule": "golang:norule"}},
 {"name": "badout", "languages": ["Go"], "categories": ["Linter"], "source": {"id": "pkg:golang/example.com/x@v1"}, "bin": {"badout": "golang:badout"},
  "flint": {"lint": ["-"], "output": "nothing-known"}},
 {"name": "shfmt", "languages": ["Bash"], "categories": ["Formatter"], "source": {"id": "pkg:golang/example.com/pinned/sh@v3.0.0"}, "bin": {"shfmt": "golang:shfmt"}}
]`), 0o644)
	if err := writeRegistries(state, []userRegistry{{"acme", dir}}); err != nil {
		t.Fatal(err)
	}
	s := &sources{mason: fixture(t)}
	s.reload(state, nil)
	defer func() { extraMu.Lock(); extra = nil; extraMu.Unlock() }()
	tl := toolNamed("acmefmt")
	if tl == nil || !tl.extra || !tl.formats() || !tl.lints() || tl.program() != "acmefmt" || !tl.speaks("Go") {
		t.Fatalf("acmefmt: %+v", tl)
	}
	if toolNamed("norule") != nil || toolNamed("badout") != nil {
		t.Error("a package with no rule flint can run became a tool")
	}
	if p := s.named("shfmt"); p == nil || p.from != "acme" || p.version() != "v3.0.0" {
		t.Errorf("the user's shfmt does not win: %+v", p)
	}
	if p := s.named("stylua"); p == nil || p.from != "mason-registry" {
		t.Errorf("stylua: %+v", p)
	}
	// a registry tool is never taken from the PATH: flint would refuse to start it
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "acmefmt"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin)
	if p, _ := find(tl, "", "", state); p != "" {
		t.Errorf("found on the PATH: %s", p)
	}
	// the copy kept from the last read serves when the address is gone
	os.Remove(filepath.Join(dir, "registry.json"))
	s.reload(state, nil)
	if toolNamed("acmefmt") == nil || s.errs["acme"] == "" {
		t.Errorf("the kept copy was not used, or the failure not noted: %q", s.errs["acme"])
	}
}

func TestRegistryNamesAndAddresses(t *testing.T) {
	none := func(string) bool { return false }
	for where, want := range map[string]string{
		"https://example.com/tools/registry.json":                                         "tools",
		"https://github.com/acme/fmt-registry/releases/latest/download/registry.json.zip": "fmt-registry",
		"https://example.com/":      "example.com",
		"/Users/me/acme tools":      "acmetools",
		"/srv/registries/team.json": "team",
		"/srv/mason-registry":       "registry",
	} {
		if got := registryName(where, none); got != want {
			t.Errorf("%s: %s, want %s", where, got, want)
		}
	}
	if got := registryName("/srv/team.json", func(n string) bool { return n == "team" }); got != "team-2" {
		t.Errorf("a taken name: %s", got)
	}
	for _, bad := range []string{"http://example.com/r.json", "ftp://x/y", "relative/folder", "/no/such/folder/here"} {
		if checkWhere(bad) == nil {
			t.Errorf("%s was taken as a registry", bad)
		}
	}
	if err := checkWhere("https://example.com/r.json"); err != nil {
		t.Error(err)
	}
}
