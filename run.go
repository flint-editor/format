package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	formatLimit = 8 * time.Second // flint's own limit on a format request is 10 seconds
	lintLimit   = 30 * time.Second
	diskLimit   = 2 * time.Minute // a linter that reads the project (golangci-lint's first run compiles)
	outputLimit = 16 << 20
)

type capped struct {
	bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > outputLimit {
		c.over = true
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

// start runs a tool's program in the file's folder, the text on its standard input: what it
// wrote, its exit code, and an error when it could not be started, ran out of time or wrote too
// much.
func start(ctx context.Context, limit time.Duration, program string, args []string, file string, stdin []byte) (out, errOut []byte, code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	dir := filepath.Dir(file)
	argv := make([]string, len(args))
	for i, a := range args {
		argv[i] = strings.NewReplacer("{file}", file, "{dir}", dir).Replace(a)
	}
	cmd := exec.CommandContext(ctx, program, argv...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(stdin)
	var o, e capped
	cmd.Stdout, cmd.Stderr = &o, &e
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, nil, -1, errors.New("took longer than " + limit.String())
	}
	if o.over {
		return nil, nil, -1, errors.New("wrote too much")
	}
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return nil, nil, -1, runErr
	}
	return o.Bytes(), e.Bytes(), cmd.ProcessState.ExitCode(), nil
}

// complaint is the first line of what a tool wrote about its failure, for a toast.
func complaint(b []byte) string {
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(l) > 160 {
				l = l[:160]
			}
			return l
		}
	}
	return ""
}
