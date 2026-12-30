package sys

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// detach puts a command in its own process group, so that Ctrl-C in a terminal
// does not reach a package manager in the middle of a transaction.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// ErrLocked means another patchtide process is running.
var ErrLocked = errors.New("another patchtide run is in progress")

// Lock takes an exclusive lock that the kernel releases when the process ends.
func Lock(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// RootOnly returns an error if anyone but root could replace the file at path:
// the file and every directory above it must belong to root and must not be
// writable by group or others. Sticky directories such as /tmp are refused too.
func RootOnly(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	for p := real; ; p = filepath.Dir(p) {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		raw, ok := st.Sys().(*syscall.Stat_t)
		if !ok || raw.Uid != 0 {
			return fmt.Errorf("%s is not owned by root", p)
		}
		if st.Mode().Perm()&0o002 != 0 || (st.Mode().Perm()&0o020 != 0 && raw.Gid != 0) {
			return fmt.Errorf("%s is writable by users other than root", p)
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}
