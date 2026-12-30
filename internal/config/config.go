// Package config reads patchtide's configuration file.
//
// The format is a plain INI file: [section], key = value, # comments. Unknown
// sections and keys are errors, because a silently ignored typo in a security
// tool is worse than a refusal to start.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// DefaultPath is where patchtide looks for its configuration.
const DefaultPath = "/etc/patchtide/patchtide.conf"

// Config is the complete configuration.
type Config struct {
	Mode   string // apply, notify
	Window Window

	Runtimes       string   // all, security, none
	BranchUpgrades string   // hold, allow
	Only           []string // runtime keys; empty means every runtime
	Upstream       []string // go, nodejs

	System  string // security, all, none
	Exclude []string

	Restart      string // auto, notify
	NeverRestart []string

	HealthCommands []string
	HealthURLs     []string
	HealthSettle   time.Duration
	HealthTimeout  time.Duration

	Rollback bool
	Reboot   string // notify, auto

	PreHook  string
	PostHook string

	WebhookURL    string
	SlackURL      string
	DiscordURL    string
	TelegramToken string
	TelegramChat  string
}

// Default returns the configuration used when a key is not set.
func Default() *Config {
	return &Config{
		Mode:           "apply",
		Runtimes:       "all",
		BranchUpgrades: "hold",
		Upstream:       []string{"go", "nodejs"},
		System:         "security",
		Restart:        "auto",
		HealthSettle:   10 * time.Second,
		HealthTimeout:  60 * time.Second,
		Rollback:       true,
		Reboot:         "notify",
	}
}

// Load reads the file at path. A missing file yields the defaults.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse reads a configuration on top of the defaults.
func Parse(r io.Reader) (*Config, error) {
	c := Default()
	keys := c.keys()
	seen := map[string]bool{}
	section := ""
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: malformed section header", n)
			}
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected key = value", n)
		}
		name := section + "." + strings.TrimSpace(key)
		set, ok := keys[name]
		if !ok {
			return nil, fmt.Errorf("line %d: unknown setting %q in section [%s]", n, strings.TrimSpace(key), section)
		}
		if err := set(strings.TrimSpace(value), !seen[name]); err != nil {
			return nil, fmt.Errorf("line %d: %s: %w", n, strings.TrimSpace(key), err)
		}
		seen[name] = true
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if (c.TelegramToken == "") != (c.TelegramChat == "") {
		return nil, errors.New("telegram_token and telegram_chat must be set together")
	}
	return c, nil
}

// setter stores a value. first is false when the key was already set.
type setter func(value string, first bool) error

func (c *Config) keys() map[string]setter {
	return map[string]setter{
		"general.mode":             choice(&c.Mode, "apply", "notify"),
		"general.window":           c.setWindow,
		"runtimes.updates":         choice(&c.Runtimes, "all", "security", "none"),
		"runtimes.branch_upgrades": choice(&c.BranchUpgrades, "hold", "allow"),
		"runtimes.only":            list(&c.Only),
		"runtimes.upstream":        list(&c.Upstream, "go", "nodejs"),
		"system.updates":           choice(&c.System, "security", "all", "none"),
		"system.exclude":           globs(&c.Exclude),
		"services.restart":         choice(&c.Restart, "auto", "notify"),
		"services.never_restart":   globs(&c.NeverRestart),
		"health.command":           lines(&c.HealthCommands),
		"health.url":               lines(&c.HealthURLs),
		"health.settle":            duration(&c.HealthSettle),
		"health.timeout":           duration(&c.HealthTimeout),
		"rollback.enabled":         boolean(&c.Rollback),
		"reboot.policy":            choice(&c.Reboot, "notify", "auto"),
		"hooks.pre":                text(&c.PreHook),
		"hooks.post":               text(&c.PostHook),
		"notify.webhook_url":       text(&c.WebhookURL),
		"notify.slack_url":         text(&c.SlackURL),
		"notify.discord_url":       text(&c.DiscordURL),
		"notify.telegram_token":    text(&c.TelegramToken),
		"notify.telegram_chat":     text(&c.TelegramChat),
	}
}

func text(dst *string) setter {
	return func(v string, _ bool) error { *dst = v; return nil }
}

func choice(dst *string, allowed ...string) setter {
	return func(v string, _ bool) error {
		if !slices.Contains(allowed, v) {
			return fmt.Errorf("%q is not one of: %s", v, strings.Join(allowed, ", "))
		}
		*dst = v
		return nil
	}
}

func boolean(dst *bool) setter {
	return func(v string, _ bool) error {
		switch strings.ToLower(v) {
		case "yes", "true", "on", "1":
			*dst = true
		case "no", "false", "off", "0":
			*dst = false
		default:
			return fmt.Errorf("%q is not yes or no", v)
		}
		return nil
	}
}

func duration(dst *time.Duration) setter {
	return func(v string, _ bool) error {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 || d > time.Hour {
			return fmt.Errorf("%q is not a duration between 0s and 1h", v)
		}
		*dst = d
		return nil
	}
}

// list reads comma separated values. A repeated key adds to the list, and the
// first one replaces the default.
func list(dst *[]string, allowed ...string) setter {
	return func(v string, first bool) error {
		if first {
			*dst = nil
		}
		for _, item := range strings.Split(v, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if len(allowed) > 0 && !slices.Contains(allowed, item) {
				return fmt.Errorf("%q is not one of: %s", item, strings.Join(allowed, ", "))
			}
			*dst = append(*dst, item)
		}
		return nil
	}
}

func globs(dst *[]string) setter {
	set := list(dst)
	return func(v string, first bool) error {
		if err := set(v, first); err != nil {
			return err
		}
		for _, g := range *dst {
			if _, err := path.Match(g, ""); err != nil {
				return fmt.Errorf("%q is not a valid pattern", g)
			}
		}
		return nil
	}
}

// lines keeps each value whole, because commands and URLs may contain commas.
func lines(dst *[]string) setter {
	return func(v string, _ bool) error {
		if v != "" {
			*dst = append(*dst, v)
		}
		return nil
	}
}

func (c *Config) setWindow(v string, _ bool) error {
	w, err := ParseWindow(v)
	c.Window = w
	return err
}

// MatchAny reports whether name matches one of the shell patterns.
func MatchAny(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		ok, _ := path.Match(p, name)
		return ok
	})
}

// Window is a daily time range in local time. The zero value is always open.
type Window struct {
	set        bool
	start, end int // minutes after midnight
}

// ParseWindow reads "HH:MM-HH:MM". An empty string is an always open window.
func ParseWindow(s string) (Window, error) {
	if s == "" {
		return Window{}, nil
	}
	from, to, ok := strings.Cut(s, "-")
	if ok {
		a, errA := time.Parse("15:04", strings.TrimSpace(from))
		b, errB := time.Parse("15:04", strings.TrimSpace(to))
		if errA == nil && errB == nil && !a.Equal(b) {
			return Window{true, a.Hour()*60 + a.Minute(), b.Hour()*60 + b.Minute()}, nil
		}
	}
	return Window{}, fmt.Errorf("%q is not a time range such as 02:00-05:00", s)
}

// Open reports whether t falls inside the window.
func (w Window) Open(t time.Time) bool {
	if !w.set {
		return true
	}
	now := t.Hour()*60 + t.Minute()
	if w.start < w.end {
		return now >= w.start && now < w.end
	}
	return now >= w.start || now < w.end
}

func (w Window) String() string {
	if !w.set {
		return "always"
	}
	return fmt.Sprintf("%02d:%02d-%02d:%02d", w.start/60, w.start%60, w.end/60, w.end%60)
}
