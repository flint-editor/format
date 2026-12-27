package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Where a tool's program was found.
const (
	fromProject   = "project"   // the project's own: node_modules/.bin, .venv/bin
	fromInstalled = "installed" // installed by this extension, into its state folder
	fromPath      = "PATH"
)

// localDirs are the folders, under a project folder, that hold the project's own tools.
var localDirs = []string{"node_modules/.bin", ".venv/bin", "venv/bin"}

func isProgram(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	return runtime.GOOS == "windows" || st.Mode()&0o111 != 0
}

// findLocal looks for program in the project's own tool folders, from the file's folder up to
// the project folder: a monorepo package's copy wins over the root's.
func findLocal(program, file, project string) string {
	if project == "" {
		return ""
	}
	dir := project
	if file != "" && within(file, project) {
		dir = filepath.Dir(file)
	}
	for {
		for _, l := range localDirs {
			if p := filepath.Join(dir, filepath.FromSlash(l), program); isProgram(p) {
				return p
			}
		}
		if dir == project || !within(dir, project) {
			return ""
		}
		dir = filepath.Dir(dir)
	}
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// installed reads STATE/installed.ini: "NAME = PATH", the programs this extension installed.
func installed(state string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(filepath.Join(state, "installed.ini"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// find is the program to start for a tool and where it came from: the project's own copy, then
// the one this extension installed, then the PATH. "" when there is none.
func find(t *tool, file, project, state string) (path, from string) {
	if p := findLocal(t.program(), file, project); p != "" {
		return p, fromProject
	}
	if state != "" {
		if p := installed(state)[t.name]; p != "" && isProgram(p) {
			return p, fromInstalled
		}
	}
	if t.extra {
		return "", "" // not in the manifest's run list: flint would refuse a copy on the PATH
	}
	if p, err := exec.LookPath(t.program()); err == nil {
		return p, fromPath
	}
	return "", ""
}
