package pkgmgr

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/saman-ab/patchtide/internal/sys"
)

// script answers commands by the first matching prefix and records them.
type script struct {
	answers [][2]string
	codes   map[string]int
	calls   []string
}

func (s *script) Run(_ context.Context, name string, args ...string) (sys.Result, error) {
	call := name + " " + strings.Join(args, " ")
	s.calls = append(s.calls, call)
	for _, a := range s.answers {
		if strings.HasPrefix(call, a[0]) {
			return sys.Result{Stdout: a[1], Code: s.codes[a[0]]}, nil
		}
	}
	return sys.Result{}, fmt.Errorf("unexpected command: %s", call)
}

const aptUpgrade = `NOTE: This is only a simulation!
Inst libc6 [2.36-9] (2.36-9+deb12u10 Debian:12.10/stable, Debian-Security:12/stable-security [amd64]) []
Inst libc6:i386 [2.36-9] (2.36-9+deb12u10 Debian-Security:12/stable-security [i386])
Inst php8.3-cli [8.3.1-1+0~20240101] (8.3.9-1+0~20240701 deb.sury.org:bookworm [amd64])
Inst curl [7.81.0-1ubuntu1.1] (7.81.0-1ubuntu1.20 Ubuntu:22.04/jammy-updates [amd64])
Inst tzdata [2024a] (2024b Debian:12.10/stable [all])
Inst linux-image-6.1.0-20-amd64 (6.1.85-1 Debian-Security:12/stable-security [amd64])
Conf libc6 (2.36-9+deb12u10 Debian:12.10/stable [amd64])
`

func TestAptPending(t *testing.T) {
	run := &script{answers: [][2]string{
		{"apt-get -s", aptUpgrade},
		{"apt-cache madison php8.3-cli curl tzdata", ` php8.3-cli | 8.3.9-1+0~20240701 | https://packages.sury.org/php bookworm/main amd64 Packages
      curl | 7.81.0-1ubuntu1.20 | http://archive.ubuntu.com/ubuntu jammy-updates/main amd64 Packages
      curl | 7.81.0-1ubuntu1.18 | http://security.ubuntu.com/ubuntu jammy-security/main amd64 Packages
      curl | 7.81.0-1 | http://archive.ubuntu.com/ubuntu jammy/main amd64 Packages
    tzdata | 2024b | http://deb.debian.org/debian bookworm/main amd64 Packages
`},
	}}
	got, err := (&Apt{Run: run}).Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Update{
		{"libc6", "libc6", "2.36-9", "2.36-9+deb12u10", true},
		{"libc6", "libc6:i386", "2.36-9", "2.36-9+deb12u10", true},
		{"php8.3-cli", "php8.3-cli", "8.3.1-1+0~20240101", "8.3.9-1+0~20240701", false},
		// A security version lies between the installed one and the candidate.
		{"curl", "curl", "7.81.0-1ubuntu1.1", "7.81.0-1ubuntu1.20", true},
		{"tzdata", "tzdata", "2024a", "2024b", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestAptRefusesHeldDependency(t *testing.T) {
	run := &script{answers: [][2]string{{"apt-get -s", "Inst a [1] (2 x [amd64])\nInst nodejs [20.1] (22.1 x [amd64])\n"}}}
	err := (&Apt{Run: run}).Upgrade(context.Background(), []Update{{Name: "a", ID: "a", Candidate: "2"}}, []Update{{Name: "nodejs", ID: "nodejs", Candidate: "22.1"}})
	if err == nil || !strings.Contains(err.Error(), "held back") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range run.calls {
		if !strings.HasPrefix(c, "apt-get -s") {
			t.Errorf("ran %q", c)
		}
	}
}

func TestAptUpgradeRestoresAutoMarks(t *testing.T) {
	run := &script{answers: [][2]string{
		{"apt-get -s", "Inst a [1] (2 x [amd64])\n"},
		{"apt-mark showauto a b", "b\n"},
		{"apt-get install", ""},
		{"apt-mark auto b", ""},
	}}
	err := (&Apt{Run: run}).Upgrade(context.Background(), []Update{{ID: "a", Candidate: "2"}, {ID: "b", Candidate: "3"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if last := run.calls[len(run.calls)-1]; last != "apt-mark auto b" {
		t.Errorf("last command = %q", last)
	}
	install := run.calls[len(run.calls)-2]
	for _, want := range []string{"a=2", "b=3", "--only-upgrade", "--no-remove", "--force-confold"} {
		if !strings.Contains(install, want) {
			t.Errorf("%q lacks %s", install, want)
		}
	}
}

func TestDebName(t *testing.T) {
	name, version, ok := debName("php-common_2%3a93+deb12u1_all.deb")
	if !ok || name != "php-common" || version != "2:93+deb12u1" {
		t.Errorf("got %q %q %v", name, version, ok)
	}
}

func TestCompareDebian(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"1.0-1", "1.0-1", 0},
		{"1.0-1", "1.0-2", -1},
		{"1.9", "1.10", -1},
		{"1:1.0", "2.0", 1},
		{"1.0~rc1", "1.0", -1},
		{"1.0", "1.0a", -1},
		{"1.0a", "1.0+b", -1},
		{"2.36-9", "2.36-9+deb12u10", -1},
		{"2.36-9+deb12u2", "2.36-9+deb12u10", -1},
		{"7.81.0-1ubuntu1.18", "7.81.0-1ubuntu1.1", 1},
		{"0:1.0", "1.0", 0},
		{"1.0-0", "1.0", 0},
	} {
		if got := CompareDebian(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareDebian(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		if got := CompareDebian(tc.b, tc.a); got != -tc.want {
			t.Errorf("CompareDebian(%s, %s) = %d, want %d", tc.b, tc.a, got, -tc.want)
		}
	}
}

func TestDnfPending(t *testing.T) {
	run := &script{
		answers: [][2]string{
			{"dnf -q check-update --security", "\nopenssl-libs.x86_64   1:3.0.7-28.el9_4   baseos\n"},
			{"dnf -q check-update", `
openssl-libs.x86_64                 1:3.0.7-28.el9_4          baseos
a-package-with-an-extremely-long-name-that-dnf-wraps.noarch
                                    2.0-1.el9                 appstream
nodejs.x86_64                       1:20.18.2-1.el9           appstream
brand-new.x86_64                    1.0-1                     appstream
Obsoleting Packages
old.x86_64                          9-9                       appstream
`},
			{"rpm -qa", `openssl-libs.x86_64|1:3.0.7-24.el9
a-package-with-an-extremely-long-name-that-dnf-wraps.noarch|0:1.0-1.el9
nodejs.x86_64|1:20.1.0-1.el9
kernel.x86_64|0:5.14.0-1
kernel.x86_64|0:5.14.0-2
gpg-pubkey.(none)|0:1-1
old.x86_64|0:9-8
`},
		},
		codes: map[string]int{"dnf -q check-update --security": 100, "dnf -q check-update": 100},
	}
	d := &Dnf{Run: run}
	updates, err := d.Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Update{}
	for _, u := range updates {
		got[u.ID] = u
	}
	want := map[string]Update{
		"openssl-libs.x86_64": {"openssl-libs", "openssl-libs.x86_64", "1:3.0.7-24.el9", "1:3.0.7-28.el9_4", true},
		"a-package-with-an-extremely-long-name-that-dnf-wraps.noarch": {
			"a-package-with-an-extremely-long-name-that-dnf-wraps",
			"a-package-with-an-extremely-long-name-that-dnf-wraps.noarch", "1.0-1.el9", "2.0-1.el9", false},
		"nodejs.x86_64": {"nodejs", "nodejs.x86_64", "1:20.1.0-1.el9", "1:20.18.2-1.el9", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	installed, err := d.Installed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if installed["kernel.x86_64"] != "5.14.0-1,5.14.0-2" {
		t.Errorf("kernel = %q", installed["kernel.x86_64"])
	}
}

func TestDnfRestore(t *testing.T) {
	run := &script{answers: [][2]string{{"dnf -y -q downgrade", ""}}}
	err := (&Dnf{Run: run}).Restore(context.Background(), []Change{
		{ID: "nodejs.x86_64", From: "1:20.1.0-1.el9", To: "1:20.18.2-1.el9"},
		{ID: "kernel.x86_64", From: "5-1", To: "5-1,5-2"},
		{ID: "new.noarch", To: "1-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := run.calls[0]; got != "dnf -y -q downgrade nodejs-1:20.1.0-1.el9.x86_64" {
		t.Errorf("ran %q", got)
	}
}

func TestApk(t *testing.T) {
	run := &script{answers: [][2]string{
		{"apk upgrade -s", "(1/2) Upgrading busybox (1.36.1-r15 -> 1.36.1-r19)\nExecuting busybox-1.36.1-r19.trigger\n(2/2) Upgrading python3 (3.11.6-r1 -> 3.11.11-r0)\nOK: 8 MiB\n"},
		{"apk info -v", "busybox-1.36.1-r15\nca-certificates-bundle-20230506-r0\n"},
		{"apk info -W", "/usr/bin/python3.11 is owned by python3-3.11.6-r1\n"},
	}}
	a := &Apk{Run: run}
	updates, err := a.Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || updates[1] != (Update{"python3", "python3", "3.11.6-r1", "3.11.11-r0", true}) {
		t.Errorf("updates = %+v", updates)
	}
	installed, err := a.Installed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"busybox": "1.36.1-r15", "ca-certificates-bundle": "20230506-r0"}; !reflect.DeepEqual(installed, want) {
		t.Errorf("installed = %v", installed)
	}
	if owner, ok := a.Owner(context.Background(), "/usr/bin/python3.11"); !ok || owner != "python3" {
		t.Errorf("owner = %q", owner)
	}
}

func TestDiff(t *testing.T) {
	got := Diff(map[string]string{"a": "1", "b": "1", "c": "1"}, map[string]string{"a": "1", "b": "2", "d": "1"})
	want := []Change{{"b", "1", "2"}, {"c", "1", ""}, {"d", "", "1"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
