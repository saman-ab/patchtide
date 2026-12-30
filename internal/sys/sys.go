// Package sys wraps the few operating system facilities patchtide needs:
// running commands, taking a lock and checking who controls a path.
package sys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Result is the outcome of a command that could be started.
type Result struct {
	Stdout string
	Stderr string
	Code   int
}

// Runner runs external commands. Tests replace it with a fake.
type Runner interface {
	// Run returns an error only when the command could not be run to
	// completion. A non-zero exit status is reported in Result.Code.
	Run(ctx context.Context, name string, args ...string) (Result, error)
}

// Exec is the Runner that starts real processes.
type Exec struct{}

const safePath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func environment() []string {
	return append(os.Environ(),
		"PATH="+safePath,
		"LC_ALL=C",
		"LANGUAGE=C",
		"DEBIAN_FRONTEND=noninteractive",
		"DEBIAN_PRIORITY=critical",
		"APT_LISTCHANGES_FRONTEND=none",
		"APT_LISTBUGS_FRONTEND=none",
		// patchtide restarts services itself, after recording their state.
		"NEEDRESTART_SUSPEND=1",
	)
}

// Run implements Runner.
func (Exec) Run(ctx context.Context, name string, args ...string) (Result, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = environment()
	// A daemon started by a maintainer script may keep our pipes open.
	cmd.WaitDelay = 10 * time.Second
	detach(cmd)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}

	if ctx.Err() != nil {
		return res, fmt.Errorf("%s: %w", name, ctx.Err())
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return res, nil
	case errors.As(err, &exit):
		res.Code = exit.ExitCode()
		return res, nil
	case errors.Is(err, exec.ErrWaitDelay):
		return res, nil
	default:
		return res, fmt.Errorf("%s: %w", name, err)
	}
}

// Output runs a command and turns a non-zero exit status into an error that
// carries the end of its error output.
func Output(ctx context.Context, r Runner, name string, args ...string) (string, error) {
	res, err := r.Run(ctx, name, args...)
	if err != nil {
		return res.Stdout, err
	}
	if res.Code != 0 {
		return res.Stdout, fmt.Errorf("%s exited with status %d: %s", name, res.Code, Tail(res))
	}
	return res.Stdout, nil
}

// Tail returns the last lines of a command's error output, or of its standard
// output if it wrote no errors.
func Tail(res Result) string {
	text := strings.TrimSpace(res.Stderr)
	if text == "" {
		text = strings.TrimSpace(res.Stdout)
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, " | ")
}

// Have reports whether a command exists in the system path.
func Have(name string) bool {
	for _, dir := range strings.Split(safePath, ":") {
		if st, err := os.Stat(dir + "/" + name); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}
