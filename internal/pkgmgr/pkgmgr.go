// Package pkgmgr talks to the system package manager.
package pkgmgr

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/saman-ab/patchtide/internal/sys"
)

// Update is a newer version of an installed package.
type Update struct {
	Name      string `json:"name"` // without architecture
	ID        string `json:"id"`   // name as the package manager needs it
	Current   string `json:"current"`
	Candidate string `json:"candidate"`
	Security  bool   `json:"security"`
}

// Change is a difference between two package lists. From is empty for a new
// package and To is empty for a removed one.
type Change struct {
	ID   string `json:"id"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

func (c Change) String() string {
	switch {
	case c.From == "":
		return c.ID + " " + c.To + " (new)"
	case c.To == "":
		return c.ID + " " + c.From + " (removed)"
	}
	return c.ID + " " + c.From + " -> " + c.To
}

// ErrNoRollback means the package manager cannot return to an old version.
var ErrNoRollback = errors.New("the previous package versions are not available")

// Manager is a system package manager.
type Manager interface {
	Name() string
	// Refresh downloads the current package lists.
	Refresh(ctx context.Context) error
	// Pending lists packages with a newer version. It respects holds and
	// pins that the administrator set in the package manager itself.
	Pending(ctx context.Context) ([]Update, error)
	// Installed maps package IDs to versions.
	Installed(ctx context.Context) (map[string]string, error)
	// SaveRollback keeps what is needed to undo the given updates and
	// returns the IDs that cannot be undone.
	SaveRollback(ctx context.Context, updates []Update) (missing []string, err error)
	// Upgrade installs exactly the given updates and what they depend on. It
	// must fail rather than touch a package in held or remove a package.
	Upgrade(ctx context.Context, updates, held []Update) error
	// Restore returns changed packages to their From version.
	Restore(ctx context.Context, changes []Change) error
	// Owner returns the package that installed a file.
	Owner(ctx context.Context, path string) (string, bool)
	// RebootRequired reports whether installed updates wait for a reboot.
	RebootRequired(ctx context.Context) bool
}

// Detect returns the package manager of this system.
func Detect(run sys.Runner, cacheDir string) (Manager, error) {
	switch {
	case sys.Have("apt-get") && sys.Have("dpkg-query"):
		return &Apt{Run: run, Dir: cacheDir + "/rollback"}, nil
	case sys.Have("dnf") && sys.Have("rpm"):
		return &Dnf{Run: run}, nil
	case sys.Have("apk"):
		return &Apk{Run: run}, nil
	}
	return nil, errors.New("no supported package manager found (apt, dnf or apk)")
}

// Diff compares two results of Installed.
func Diff(before, after map[string]string) []Change {
	var out []Change
	for id, to := range after {
		if from := before[id]; from != to {
			out = append(out, Change{ID: id, From: from, To: to})
		}
	}
	for id, from := range before {
		if _, ok := after[id]; !ok {
			out = append(out, Change{ID: id, From: from})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func ids(updates []Update) []string {
	out := make([]string, len(updates))
	for i, u := range updates {
		out[i] = u.ID
	}
	return out
}

func splitLines(s string) []string {
	return strings.Split(strings.TrimRight(s, "\n"), "\n")
}
