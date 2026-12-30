package pkgmgr

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/saman-ab/patchtide/internal/sys"
)

// Apt manages Debian, Ubuntu and their derivatives.
type Apt struct {
	Run sys.Runner
	Dir string // where packages for a rollback are kept

	arch string
}

// Name implements Manager.
func (a *Apt) Name() string { return "apt" }

// Refresh implements Manager.
func (a *Apt) Refresh(ctx context.Context) error {
	var err error
	for range 6 {
		var res sys.Result
		res, err = a.Run.Run(ctx, "apt-get", "update", "-q")
		if err != nil {
			return err
		}
		if res.Code == 0 {
			// apt reports an unreachable mirror as a warning and exits with 0.
			if strings.Contains(res.Stderr, "Failed to fetch") {
				return fmt.Errorf("some package lists could not be downloaded: %s", sys.Tail(res))
			}
			return nil
		}
		err = fmt.Errorf("apt-get update failed: %s", sys.Tail(res))
		if !strings.Contains(res.Stderr, "Could not get lock") {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
	return err
}

// Inst libc6 [2.36-9] (2.36-9+deb12u10 Debian:12.10/stable, Debian-Security:12/stable-security [amd64]) []
var aptInst = regexp.MustCompile(`^Inst (\S+) \[([^\]]+)\] \((\S+) (.*)\[([^\]]+)\]\)`)

func parseAptInst(out string) []Update {
	var updates []Update
	for _, line := range splitLines(out) {
		m := aptInst.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name, _, _ := strings.Cut(m[1], ":")
		updates = append(updates, Update{
			Name: name, ID: m[1], Current: m[2], Candidate: m[3],
			Security: isAptSecurity(m[4]),
		})
	}
	return updates
}

func isAptSecurity(origin string) bool {
	return strings.Contains(origin, "-security") || strings.Contains(origin, "Debian-Security")
}

// Pending implements Manager.
func (a *Apt) Pending(ctx context.Context) ([]Update, error) {
	out, err := sys.Output(ctx, a.Run, "apt-get", "-s", "-q", "-o", "Debug::NoLocking=1", "upgrade", "--with-new-pkgs")
	if err != nil {
		return nil, err
	}
	updates := parseAptInst(out)

	// A later bug fix release hides the security origin of the version it
	// replaces. Look for a security version between the two.
	var unknown []string
	for _, u := range updates {
		if !u.Security {
			unknown = append(unknown, u.ID)
		}
	}
	if len(unknown) == 0 {
		return updates, nil
	}
	versions, err := a.madison(ctx, unknown)
	if err != nil {
		return nil, err
	}
	for i := range updates {
		for _, v := range versions[updates[i].Name] {
			if v.security && CompareDebian(v.version, updates[i].Current) > 0 {
				updates[i].Security = true
			}
		}
	}
	return updates, nil
}

type aptVersion struct {
	version  string
	security bool
}

// madison lists the versions that the configured repositories offer.
func (a *Apt) madison(ctx context.Context, pkgs []string) (map[string][]aptVersion, error) {
	out, err := sys.Output(ctx, a.Run, "apt-cache", append([]string{"madison"}, pkgs...)...)
	if err != nil {
		return nil, err
	}
	versions := map[string][]aptVersion{}
	for _, line := range splitLines(out) {
		f := strings.SplitN(line, "|", 3)
		if len(f) != 3 || !strings.HasSuffix(strings.TrimSpace(f[2]), "Packages") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSpace(f[0]), ":")
		versions[name] = append(versions[name], aptVersion{strings.TrimSpace(f[1]), isAptSecurity(f[2])})
	}
	return versions, nil
}

// Installed implements Manager.
func (a *Apt) Installed(ctx context.Context) (map[string]string, error) {
	if a.arch == "" {
		out, err := sys.Output(ctx, a.Run, "dpkg", "--print-architecture")
		if err != nil {
			return nil, err
		}
		a.arch = strings.TrimSpace(out)
	}
	out, err := sys.Output(ctx, a.Run, "dpkg-query", "-W", "-f", `${db:Status-Status}|${Package}|${Architecture}|${Version}\n`)
	if err != nil {
		return nil, err
	}
	pkgs := map[string]string{}
	for _, line := range splitLines(out) {
		f := strings.Split(line, "|")
		if len(f) != 4 || f[0] == "not-installed" || f[0] == "config-files" {
			continue
		}
		id := f[1]
		if f[2] != a.arch && f[2] != "all" {
			id += ":" + f[2]
		}
		pkgs[id] = f[3]
	}
	return pkgs, nil
}

// SaveRollback downloads the installed versions while the repositories still
// have them, and falls back to apt's own cache.
func (a *Apt) SaveRollback(ctx context.Context, updates []Update) ([]string, error) {
	if err := os.RemoveAll(a.Dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(a.Dir, 0o755); err != nil {
		return nil, err
	}
	versions, err := a.madison(ctx, ids(updates))
	if err != nil {
		return nil, err
	}
	var missing, fetch []string
	for _, u := range updates {
		if a.fromCache(u) {
			continue
		}
		available := false
		for _, v := range versions[u.Name] {
			available = available || v.version == u.Current
		}
		if available {
			fetch = append(fetch, u.ID+"="+u.Current)
		} else {
			missing = append(missing, u.ID)
		}
	}
	if len(fetch) > 0 {
		// apt-get download writes to the working directory.
		args := append([]string{"-c", `cd "$1" && shift && exec apt-get download -q "$@"`, "sh", a.Dir}, fetch...)
		if _, err := sys.Output(ctx, a.Run, "/bin/sh", args...); err != nil {
			return missing, err
		}
	}
	return missing, nil
}

func (a *Apt) fromCache(u Update) bool {
	pattern := "/var/cache/apt/archives/" + u.Name + "_" + strings.ReplaceAll(u.Current, ":", "%3a") + "_*.deb"
	files, _ := filepath.Glob(pattern)
	if len(files) != 1 {
		return false
	}
	return os.Link(files[0], filepath.Join(a.Dir, filepath.Base(files[0]))) == nil
}

var aptInstall = []string{
	"install", "-y", "-q",
	"-o", "DPkg::Lock::Timeout=600",
	"-o", "Dpkg::Options::=--force-confdef",
	"-o", "Dpkg::Options::=--force-confold",
}

func aptArgs(extra ...string) []string {
	return append(append([]string{}, aptInstall...), extra...)
}

// Upgrade implements Manager.
func (a *Apt) Upgrade(ctx context.Context, updates, held []Update) error {
	a.finishInterrupted(ctx)

	pins := pinned(updates)
	if err := a.simulate(ctx, pins, held); err != nil {
		// One package that cannot be installed must not block the others.
		var usable []string
		for _, pin := range pins {
			if a.simulate(ctx, []string{pin}, held) == nil {
				usable = append(usable, pin)
			}
		}
		if len(usable) == 0 || len(usable) == len(pins) {
			return err
		}
		if a.simulate(ctx, usable, held) != nil {
			return err
		}
		pins = usable
	}

	// Naming a package on the command line can mark it as manually installed,
	// which would keep it from ever being removed by apt autoremove.
	bare := make([]string, len(pins))
	for i, pin := range pins {
		bare[i], _, _ = strings.Cut(pin, "=")
	}
	auto, _ := sys.Output(ctx, a.Run, "apt-mark", append([]string{"showauto"}, bare...)...)

	_, err := sys.Output(ctx, a.Run, "apt-get", append(aptArgs("--only-upgrade", "--no-remove"), pins...)...)

	if marked := strings.Fields(auto); len(marked) > 0 {
		if _, markErr := sys.Output(ctx, a.Run, "apt-mark", append([]string{"auto"}, marked...)...); err == nil {
			err = markErr
		}
	}
	return err
}

// finishInterrupted completes an installation that was cut off, for example by
// a power failure. Until then dpkg refuses all other work.
func (a *Apt) finishInterrupted(ctx context.Context) {
	if files, _ := filepath.Glob("/var/lib/dpkg/updates/*"); len(files) > 0 {
		// A failure here shows up again in the installation that follows.
		_, _ = a.Run.Run(ctx, "dpkg", "--configure", "-a", "--force-confdef", "--force-confold")
	}
}

func pinned(updates []Update) []string {
	pins := make([]string, len(updates))
	for i, u := range updates {
		pins[i] = u.ID + "=" + u.Candidate
	}
	return pins
}

func (a *Apt) simulate(ctx context.Context, pins []string, held []Update) error {
	out, err := sys.Output(ctx, a.Run, "apt-get", append([]string{"-s", "-o", "Debug::NoLocking=1", "install", "--only-upgrade", "--no-remove"}, pins...)...)
	if err != nil {
		return err
	}
	for _, u := range parseAptInst(out) {
		for _, h := range held {
			if u.ID == h.ID {
				return fmt.Errorf("the update also needs %s %s, which is held back", h.ID, h.Candidate)
			}
		}
	}
	return nil
}

// Restore implements Manager.
func (a *Apt) Restore(ctx context.Context, changes []Change) error {
	files, _ := filepath.Glob(a.Dir + "/*.deb")
	var debs []string
	for _, file := range files {
		name, version, ok := debName(filepath.Base(file))
		if !ok {
			continue
		}
		for _, c := range changes {
			bare, _, _ := strings.Cut(c.ID, ":")
			if bare == name && c.From == version && c.To != "" {
				debs = append(debs, file)
				break
			}
		}
	}
	if len(debs) == 0 {
		return ErrNoRollback
	}
	_, err := sys.Output(ctx, a.Run, "apt-get", append(aptArgs("--allow-downgrades", "--no-remove"), debs...)...)
	return err
}

// debName splits name_version_arch.deb.
func debName(file string) (name, version string, ok bool) {
	f := strings.Split(strings.TrimSuffix(file, ".deb"), "_")
	if len(f) != 3 {
		return "", "", false
	}
	version, err := url.PathUnescape(f[1])
	return f[0], version, err == nil
}

// Owner implements Manager.
func (a *Apt) Owner(ctx context.Context, path string) (string, bool) {
	// Before the /usr merge packages recorded /bin and /lib paths.
	for _, p := range []string{path, strings.TrimPrefix(path, "/usr")} {
		res, err := a.Run.Run(ctx, "dpkg-query", "-S", p)
		if err != nil || res.Code != 0 {
			continue
		}
		for _, line := range splitLines(res.Stdout) {
			owner, _, ok := strings.Cut(line, ": ")
			if ok && !strings.HasPrefix(line, "diversion ") {
				owner, _, _ = strings.Cut(owner, ",")
				owner, _, _ = strings.Cut(owner, ":")
				return owner, true
			}
		}
	}
	return "", false
}

// RebootRequired implements Manager.
func (a *Apt) RebootRequired(context.Context) bool {
	for _, f := range []string{"/run/reboot-required", "/var/run/reboot-required"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}
