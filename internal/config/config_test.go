package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	c, err := Parse(strings.NewReader(`
# comment
[general]
mode = notify
window = 23:00-04:30
[runtimes]
only = php, nodejs
upstream =
[system]
exclude = mysql-*
exclude = docker-ce, containerd.io
[health]
command = test "a,b" = "a,b"
url = http://127.0.0.1/health
settle = 5s
[rollback]
enabled = no
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != "notify" || c.Rollback || c.HealthSettle != 5*time.Second {
		t.Errorf("unexpected values: %+v", c)
	}
	if want := []string{"mysql-*", "docker-ce", "containerd.io"}; !reflect.DeepEqual(c.Exclude, want) {
		t.Errorf("exclude = %q", c.Exclude)
	}
	if want := []string{`test "a,b" = "a,b"`}; !reflect.DeepEqual(c.HealthCommands, want) {
		t.Errorf("command = %q", c.HealthCommands)
	}
	if len(c.Upstream) != 0 {
		t.Errorf("an empty value must clear the default, got %q", c.Upstream)
	}
	if c.System != "security" {
		t.Errorf("unset keys must keep the default, got %q", c.System)
	}
}

func TestParseRejectsMistakes(t *testing.T) {
	for _, in := range []string{
		"[general]\nmdoe = apply",
		"[general]\nmode = aply",
		"[general]\nwindow = 25:00-04:00",
		"[general]\nwindow = 02:00",
		"[system]\nexclude = [a",
		"[health]\nsettle = soon",
		"[rollback]\nenabled = maybe",
		"[runtimes]\nupstream = php",
		"[notify]\ntelegram_token = x",
		"[general\nmode = apply",
		"mode = apply",
		"[general]\nmode",
	} {
		if _, err := Parse(strings.NewReader(in)); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

// The example configuration documents every key with its default value.
func TestExampleConfiguration(t *testing.T) {
	raw, err := os.ReadFile("../../packaging/patchtide.conf")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Default()) {
		t.Errorf("the example differs from the defaults:\n%+v\n%+v", c, Default())
	}
	for key := range Default().keys() {
		_, name, _ := strings.Cut(key, ".")
		if !strings.Contains(string(raw), "\n"+name+" =") && !strings.Contains(string(raw), "\n#"+name+" =") {
			t.Errorf("%s is not documented", key)
		}
	}
}

func TestWindow(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		window, now string
		open        bool
	}{
		{"", "12:00", true},
		{"02:00-05:00", "02:00", true},
		{"02:00-05:00", "05:00", false},
		{"02:00-05:00", "12:00", false},
		{"23:00-04:00", "23:30", true},
		{"23:00-04:00", "03:59", true},
		{"23:00-04:00", "12:00", false},
	} {
		w, err := ParseWindow(tc.window)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.Open(at(tc.now)); got != tc.open {
			t.Errorf("window %q at %s: open = %v", tc.window, tc.now, got)
		}
	}
}
