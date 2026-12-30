package pkgmgr

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/saman-ab/patchtide/internal/sys"
)

// Dnf manages Fedora, RHEL and their rebuilds. It works with dnf 4 and dnf 5.
type Dnf struct {
	Run sys.Runner
}

// Name implements Manager.
func (d *Dnf) Name() string { return "dnf" }

// Refresh implements Manager.
func (d *Dnf) Refresh(ctx context.Context) error {
	_, err := sys.Output(ctx, d.Run, "dnf", "-q", "-y", "makecache", "--refresh")
	return err
}

var rpmArch = regexp.MustCompile(`^(\S+)\.(noarch|x86_64|x86_64_v2|i[3-6]86|aarch64|armv7hl|ppc64le|s390x|riscv64)$`)

// parseCheckUpdate reads "name.arch  version  repository" records. It works on
// words instead of lines because dnf wraps records with long names.
func parseCheckUpdate(out string) map[string]string {
	out, _, _ = strings.Cut(out, "Obsoleting Packages")
	out, _, _ = strings.Cut(out, "Obsoleting packages")
	found := map[string]string{}
	words := strings.Fields(out)
	for i := 0; i+2 < len(words); i++ {
		if rpmArch.MatchString(words[i]) {
			found[words[i]] = strings.TrimPrefix(words[i+1], "0:")
			i += 2
		}
	}
	return found
}

func (d *Dnf) checkUpdate(ctx context.Context, args ...string) (map[string]string, error) {
	res, err := d.Run.Run(ctx, "dnf", append([]string{"-q", "check-update"}, args...)...)
	if err != nil {
		return nil, err
	}
	// 100 means that updates are available.
	if res.Code != 0 && res.Code != 100 {
		return nil, fmt.Errorf("dnf check-update failed: %s", sys.Tail(res))
	}
	return parseCheckUpdate(res.Stdout), nil
}

// Pending implements Manager.
func (d *Dnf) Pending(ctx context.Context) ([]Update, error) {
	all, err := d.checkUpdate(ctx)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	security, err := d.checkUpdate(ctx, "--security")
	if err != nil {
		return nil, err
	}
	installed, err := d.Installed(ctx)
	if err != nil {
		return nil, err
	}
	var updates []Update
	for id, candidate := range all {
		current, ok := installed[id]
		if !ok {
			continue // replaces a package under another name or architecture
		}
		_, sec := security[id]
		updates = append(updates, Update{
			Name: rpmArch.FindStringSubmatch(id)[1], ID: id,
			Current: current, Candidate: candidate, Security: sec,
		})
	}
	return updates, nil
}

// Installed implements Manager. Packages such as the kernel can be installed in
// several versions at once; those are joined with a comma.
func (d *Dnf) Installed(ctx context.Context) (map[string]string, error) {
	out, err := sys.Output(ctx, d.Run, "rpm", "-qa", "--qf", `%{NAME}.%{ARCH}|%{EPOCHNUM}:%{VERSION}-%{RELEASE}\n`)
	if err != nil {
		return nil, err
	}
	pkgs := map[string]string{}
	for _, line := range splitLines(out) {
		id, version, ok := strings.Cut(line, "|")
		if !ok || strings.HasPrefix(id, "gpg-pubkey.") {
			continue
		}
		version = strings.TrimPrefix(version, "0:")
		if other, dup := pkgs[id]; dup {
			version = other + "," + version
		}
		pkgs[id] = version
	}
	return pkgs, nil
}

// SaveRollback implements Manager. dnf repositories keep older versions, so
// there is nothing to save in advance.
func (d *Dnf) SaveRollback(context.Context, []Update) ([]string, error) { return nil, nil }

// Upgrade implements Manager.
func (d *Dnf) Upgrade(ctx context.Context, updates, held []Update) error {
	args := []string{"-y", "-q", "--setopt=best=0"}
	if len(held) > 0 {
		args = append(args, "--exclude="+strings.Join(ids(held), ","))
	}
	_, err := sys.Output(ctx, d.Run, "dnf", append(append(args, "upgrade"), ids(updates)...)...)
	return err
}

// Restore implements Manager.
func (d *Dnf) Restore(ctx context.Context, changes []Change) error {
	var specs []string
	for _, c := range changes {
		if c.From == "" || c.To == "" || strings.Contains(c.From+c.To, ",") {
			continue // new packages may stay, and old kernels are still there
		}
		m := rpmArch.FindStringSubmatch(c.ID)
		if m == nil {
			continue
		}
		specs = append(specs, m[1]+"-"+c.From+"."+m[2])
	}
	if len(specs) == 0 {
		return ErrNoRollback
	}
	_, err := sys.Output(ctx, d.Run, "dnf", append([]string{"-y", "-q", "downgrade"}, specs...)...)
	return err
}

// Owner implements Manager.
func (d *Dnf) Owner(ctx context.Context, path string) (string, bool) {
	res, err := d.Run.Run(ctx, "rpm", "-qf", "--qf", `%{NAME}\n`, path)
	if err != nil || res.Code != 0 {
		return "", false
	}
	return splitLines(res.Stdout)[0], true
}

// RebootRequired implements Manager.
func (d *Dnf) RebootRequired(ctx context.Context) bool {
	res, err := d.Run.Run(ctx, "dnf", "-q", "needs-restarting", "-r")
	// The plugin may be missing, which also exits with 1.
	return err == nil && res.Code == 1 && strings.Contains(res.Stdout, "eboot is required")
}
