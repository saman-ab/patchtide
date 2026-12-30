// Package service finds processes that still run replaced code, restarts their
// systemd units and checks that units survived an update.
package service

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/saman-ab/patchtide/internal/sys"
)

// protected units are never restarted: doing so ends logins, stops every
// container or leaves the machine half working. They need a planned restart.
var protected = []string{
	"dbus*.service", "systemd-logind.service", "user@*.service", "getty@*.service",
	"serial-getty@*.service", "gdm*.service", "lightdm.service", "sddm.service",
	"display-manager.service", "docker.service", "containerd.service",
	"podman*.service", "libvirtd.service", "patchtide*.service",
}

// Protected reports whether patchtide refuses to restart a unit.
func Protected(unit string) bool {
	return slices.ContainsFunc(protected, func(p string) bool {
		ok, _ := path.Match(p, unit)
		return ok
	})
}

// Systemd controls units through systemctl.
type Systemd struct {
	Run sys.Runner
}

// Available reports whether systemd is running.
func Available() bool {
	_, err := os.Stat("/run/systemd/system")
	return err == nil
}

// State is what patchtide remembers about a unit.
type State struct {
	Active   string
	Sub      string
	Restarts int
}

// Units returns the state of all loaded services.
func (s Systemd) Units(ctx context.Context) (map[string]State, error) {
	out, err := sys.Output(ctx, s.Run, "systemctl", "show", "*.service", "-p", "Id", "-p", "ActiveState", "-p", "SubState", "-p", "NRestarts")
	if err != nil {
		return nil, err
	}
	return parseUnits(out), nil
}

func parseUnits(out string) map[string]State {
	units := map[string]State{}
	for _, block := range strings.Split(out, "\n\n") {
		var id string
		var st State
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, "=")
			switch key {
			case "Id":
				id = value
			case "ActiveState":
				st.Active = value
			case "SubState":
				st.Sub = value
			case "NRestarts":
				st.Restarts, _ = strconv.Atoi(value)
			}
		}
		if id != "" {
			units[id] = st
		}
	}
	return units
}

// Broken compares unit states and describes units that ran before the update and
// do not work now. early and late are two samples taken after the update: a
// restart counter that grows between them means the unit is crash looping.
func Broken(before, early, late map[string]State) []string {
	var broken []string
	for unit, was := range before {
		if was.Active != "active" || was.Sub != "running" {
			continue
		}
		now := late[unit]
		switch {
		case now.Active == "failed":
			broken = append(broken, unit+" failed")
		case now.Sub == "auto-restart", now.Restarts > early[unit].Restarts:
			broken = append(broken, unit+" keeps restarting")
		}
	}
	slices.Sort(broken)
	return broken
}

// Restart restarts a unit if it is running.
func (s Systemd) Restart(ctx context.Context, unit string) error {
	_, err := sys.Output(ctx, s.Run, "systemctl", "try-restart", unit)
	return err
}

// Revive starts a unit that failed.
func (s Systemd) Revive(ctx context.Context, unit string) error {
	// Without the reset, systemd may refuse because of too many attempts.
	_, _ = s.Run.Run(ctx, "systemctl", "reset-failed", unit)
	_, err := sys.Output(ctx, s.Run, "systemctl", "restart", unit)
	return err
}

// Stale returns the services that have a process running code from a file that
// was replaced or deleted. Processes outside of services, such as login sessions
// and containers, are not reported.
func Stale(proc string) []string {
	var units []string
	entries, _ := os.ReadDir(proc)
	for _, e := range entries {
		if e.Name()[0] < '1' || e.Name()[0] > '9' {
			continue
		}
		dir := filepath.Join(proc, e.Name())
		cgroup, err := os.ReadFile(filepath.Join(dir, "cgroup"))
		if err != nil {
			continue
		}
		unit := unitOf(string(cgroup))
		if unit == "" || slices.Contains(units, unit) {
			continue
		}
		if usesDeletedCode(filepath.Join(dir, "maps")) {
			units = append(units, unit)
		}
	}
	slices.Sort(units)
	return units
}

// Self returns the unit this process runs in, or "".
func Self() string {
	b, _ := os.ReadFile("/proc/self/cgroup")
	return unitOf(string(b))
}

// unitOf reads /proc/PID/cgroup. Only units directly managed by the system
// instance count, so the unit must be below system.slice.
func unitOf(cgroup string) string {
	for _, line := range strings.Split(cgroup, "\n") {
		f := strings.SplitN(line, ":", 3)
		if len(f) != 3 || (f[1] != "" && f[1] != "name=systemd") {
			continue
		}
		if !strings.HasPrefix(f[2], "/system.slice/") {
			continue
		}
		for _, part := range strings.Split(f[2], "/") {
			if strings.HasSuffix(part, ".scope") {
				break
			}
			if strings.HasSuffix(part, ".service") {
				return part
			}
		}
	}
	return ""
}

func usesDeletedCode(maps string) bool {
	f, err := os.Open(maps)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if isDeletedCode(sc.Text()) {
			return true
		}
	}
	return false
}

// 7f1c2a000000-7f1c2a1e0000 r-xp 00000000 08:01 131 /usr/lib/libssl.so.3 (deleted)
func isDeletedCode(line string) bool {
	if !strings.HasSuffix(line, " (deleted)") {
		return false
	}
	i := strings.IndexByte(line, '/')
	if i < 0 || !strings.Contains(line[:i], "x") {
		return false
	}
	file := line[i:]
	for _, dir := range []string{"/usr/", "/lib", "/bin/", "/sbin/", "/opt/"} {
		if strings.HasPrefix(file, dir) {
			return true
		}
	}
	return false
}

// Reboot restarts the machine in one minute.
func (s Systemd) Reboot(ctx context.Context) error {
	if _, err := sys.Output(ctx, s.Run, "shutdown", "-r", "+1", "patchtide: rebooting to finish security updates"); err != nil {
		return fmt.Errorf("scheduling the reboot: %w", err)
	}
	return nil
}
