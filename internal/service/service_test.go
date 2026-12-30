package service

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestStale(t *testing.T) {
	proc := t.TempDir()
	add := func(pid, cgroup, maps string) {
		dir := filepath.Join(proc, pid)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"cgroup": cgroup, "maps": maps} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	const deleted = "7f00-7f01 r-xp 00000000 08:01 131 /usr/lib/x86_64-linux-gnu/libssl.so.3 (deleted)\n"
	add("10", "0::/system.slice/nginx.service\n", deleted)
	add("11", "0::/system.slice/nginx.service\n", deleted)
	add("12", "12:pids:/x\n1:name=systemd:/system.slice/system-php.slice/php@8.3.service\n", deleted)
	add("13", "0::/system.slice/redis.service\n", "7f00-7f01 r-xp 0 08:01 1 /usr/bin/redis\n")
	// Not code, or not from the system.
	add("14", "0::/system.slice/db.service\n", "7f00-7f01 rw-s 0 00:01 1 /dev/shm/x (deleted)\n7f00-7f01 r--p 0 08:01 1 /usr/share/locale/x (deleted)\n7f00-7f01 r-xp 0 00:01 1 /memfd:jit (deleted)\n")
	// Not a service of this system.
	add("15", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/x.service\n", deleted)
	add("16", "0::/system.slice/docker-abc.scope/system.slice/x.service\n", deleted)
	add("self", "0::/system.slice/self.service\n", deleted)

	if got, want := Stale(proc), []string{"nginx.service", "php@8.3.service"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Stale = %q, want %q", got, want)
	}
}

func TestBroken(t *testing.T) {
	parse := func(sub map[string][3]string) map[string]State {
		out := ""
		for id, v := range sub {
			out += "NRestarts=" + v[2] + "\nId=" + id + "\nActiveState=" + v[0] + "\nSubState=" + v[1] + "\n\n"
		}
		return parseUnits(out)
	}
	before := parse(map[string][3]string{
		"ok.service":      {"active", "running", "3"},
		"fails.service":   {"active", "running", "0"},
		"loops.service":   {"active", "running", "0"},
		"waits.service":   {"active", "running", "0"},
		"stops.service":   {"active", "running", "0"},
		"already.service": {"failed", "failed", "0"},
		"once.service":    {"active", "exited", "0"},
	})
	early := parse(map[string][3]string{
		"ok.service": {"active", "running", "0"}, "loops.service": {"active", "running", "1"},
	})
	late := parse(map[string][3]string{
		"ok.service":      {"active", "running", "0"},
		"fails.service":   {"failed", "failed", "0"},
		"loops.service":   {"active", "running", "2"},
		"waits.service":   {"activating", "auto-restart", "0"},
		"stops.service":   {"inactive", "dead", "0"},
		"already.service": {"failed", "failed", "0"},
		"once.service":    {"failed", "failed", "0"},
	})
	want := []string{"fails.service failed", "loops.service keeps restarting", "waits.service keeps restarting"}
	if got := Broken(before, early, late); !reflect.DeepEqual(got, want) {
		t.Errorf("Broken = %q, want %q", got, want)
	}
}

func TestProtected(t *testing.T) {
	for unit, want := range map[string]bool{
		"docker.service": true, "dbus-broker.service": true, "user@1000.service": true,
		"nginx.service": false, "php8.3-fpm.service": false, "ssh.service": false,
	} {
		if Protected(unit) != want {
			t.Errorf("Protected(%s) = %v", unit, !want)
		}
	}
}
