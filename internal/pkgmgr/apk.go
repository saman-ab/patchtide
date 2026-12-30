package pkgmgr

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/saman-ab/patchtide/internal/sys"
)

// Apk manages Alpine Linux.
//
// Alpine does not mark security updates. Its stable branches only receive
// security and bug fixes, so every pending update counts as one.
type Apk struct {
	Run sys.Runner
}

// Name implements Manager.
func (a *Apk) Name() string { return "apk" }

// Refresh implements Manager.
func (a *Apk) Refresh(ctx context.Context) error {
	_, err := sys.Output(ctx, a.Run, "apk", "update", "-q")
	return err
}

// (1/2) Upgrading busybox (1.36.1-r0 -> 1.36.1-r2)
var apkUpgrade = regexp.MustCompile(`Upgrading (\S+) \((\S+) -> (\S+)\)`)

func parseApkUpgrade(out string) []Update {
	var updates []Update
	for _, m := range apkUpgrade.FindAllStringSubmatch(out, -1) {
		updates = append(updates, Update{Name: m[1], ID: m[1], Current: m[2], Candidate: m[3], Security: true})
	}
	return updates
}

// Pending implements Manager.
func (a *Apk) Pending(ctx context.Context) ([]Update, error) {
	out, err := sys.Output(ctx, a.Run, "apk", "upgrade", "-s")
	if err != nil {
		return nil, err
	}
	return parseApkUpgrade(out), nil
}

var apkPackage = regexp.MustCompile(`^(.+)-([^-]+-r\d+)$`)

// Installed implements Manager.
func (a *Apk) Installed(ctx context.Context) (map[string]string, error) {
	out, err := sys.Output(ctx, a.Run, "apk", "info", "-v")
	if err != nil {
		return nil, err
	}
	pkgs := map[string]string{}
	for _, line := range splitLines(out) {
		if m := apkPackage.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			pkgs[m[1]] = m[2]
		}
	}
	return pkgs, nil
}

// SaveRollback implements Manager. Alpine mirrors drop old versions and apk
// would pin a downgraded package forever, so no update can be undone.
func (a *Apk) SaveRollback(_ context.Context, updates []Update) ([]string, error) {
	return ids(updates), nil
}

// Upgrade implements Manager.
func (a *Apk) Upgrade(ctx context.Context, updates, held []Update) error {
	names := ids(updates)
	out, err := sys.Output(ctx, a.Run, "apk", append([]string{"upgrade", "-s"}, names...)...)
	if err != nil {
		return err
	}
	for _, u := range parseApkUpgrade(out) {
		for _, h := range held {
			if u.ID == h.ID {
				return fmt.Errorf("the update also needs %s %s, which is held back", h.ID, h.Candidate)
			}
		}
	}
	_, err = sys.Output(ctx, a.Run, "apk", append([]string{"upgrade", "--wait", "600"}, names...)...)
	return err
}

// Restore implements Manager.
func (a *Apk) Restore(context.Context, []Change) error { return ErrNoRollback }

// Owner implements Manager.
func (a *Apk) Owner(ctx context.Context, path string) (string, bool) {
	res, err := a.Run.Run(ctx, "apk", "info", "-W", path)
	if err != nil || res.Code != 0 {
		return "", false
	}
	_, owner, ok := strings.Cut(strings.TrimSpace(res.Stdout), " is owned by ")
	if !ok {
		return "", false
	}
	if m := apkPackage.FindStringSubmatch(owner); m != nil {
		owner = m[1]
	}
	return owner, true
}

// RebootRequired implements Manager.
func (a *Apk) RebootRequired(context.Context) bool { return false }
