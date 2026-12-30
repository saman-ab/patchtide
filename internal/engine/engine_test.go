package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/saman-ab/patchtide/internal/config"
	"github.com/saman-ab/patchtide/internal/pkgmgr"
	"github.com/saman-ab/patchtide/internal/state"
	"github.com/saman-ab/patchtide/internal/sys"
)

func update(name, from, to string, security bool) pkgmgr.Update {
	return pkgmgr.Update{Name: name, ID: name, Current: from, Candidate: to, Security: security}
}

func names(items []Item) string {
	var out []string
	for _, i := range items {
		out = append(out, i.Name)
	}
	return strings.Join(out, " ")
}

func TestSelect(t *testing.T) {
	updates := []pkgmgr.Update{
		update("php8.3-fpm", "8.3.1-1", "8.3.9-1", false),
		update("nodejs", "20.1.0", "22.0.0", false),
		update("openssl", "3.0-1", "3.0-2", true),
		update("vim", "9.0", "9.1", false),
		update("mysql-server", "8.0.1", "8.0.2", true),
	}
	for _, tc := range []struct {
		name        string
		change      func(*config.Config)
		rejected    map[string]string
		apply, held string
	}{
		{"defaults", func(*config.Config) {}, nil, "mysql-server openssl php8.3-fpm", "nodejs"},
		{"security only", func(c *config.Config) { c.Runtimes = "security" }, nil, "mysql-server openssl", ""},
		{"runtimes only", func(c *config.Config) { c.System = "none" }, nil, "php8.3-fpm", "nodejs"},
		{"one runtime", func(c *config.Config) { c.System, c.Only = "none", []string{"nodejs"} }, nil, "", "nodejs"},
		{"branch upgrades", func(c *config.Config) { c.BranchUpgrades = "allow" }, nil, "mysql-server nodejs openssl php8.3-fpm", ""},
		{"exclude", func(c *config.Config) { c.Exclude = []string{"mysql-*"} }, nil, "openssl php8.3-fpm", "mysql-server nodejs"},
		{"everything", func(c *config.Config) { c.System = "all" }, nil, "mysql-server openssl php8.3-fpm vim", "nodejs"},
		{"rejected", func(*config.Config) {}, map[string]string{"openssl": "3.0-2", "php8.3-fpm": "8.3.8-1"}, "mysql-server php8.3-fpm", "nodejs openssl"},
	} {
		c := config.Default()
		tc.change(c)
		apply, held := Select(c, updates, tc.rejected)
		if names(apply) != tc.apply || names(held) != tc.held {
			t.Errorf("%s: apply %q, held %q", tc.name, names(apply), names(held))
		}
	}
}

// fakePackages is a package manager in memory.
type fakePackages struct {
	installed map[string]string
	pending   []pkgmgr.Update
	saved     map[string]string
	upgrades  int
	refresh   error
}

func (f *fakePackages) Name() string                  { return "fake" }
func (f *fakePackages) Refresh(context.Context) error { return f.refresh }
func (f *fakePackages) Pending(context.Context) ([]pkgmgr.Update, error) {
	var out []pkgmgr.Update
	for _, u := range f.pending {
		if f.installed[u.ID] != u.Candidate {
			out = append(out, u)
		}
	}
	return out, nil
}
func (f *fakePackages) Installed(context.Context) (map[string]string, error) {
	return maps.Clone(f.installed), nil
}
func (f *fakePackages) SaveRollback(context.Context, []pkgmgr.Update) ([]string, error) {
	f.saved = maps.Clone(f.installed)
	return nil, nil
}
func (f *fakePackages) Upgrade(_ context.Context, updates, _ []pkgmgr.Update) error {
	f.upgrades++
	for _, u := range updates {
		f.installed[u.ID] = u.Candidate
	}
	return nil
}
func (f *fakePackages) Restore(context.Context, []pkgmgr.Change) error {
	if f.saved == nil {
		return pkgmgr.ErrNoRollback
	}
	f.installed = f.saved
	return nil
}
func (f *fakePackages) Owner(context.Context, string) (string, bool) { return "x", true }
func (f *fakePackages) RebootRequired(context.Context) bool          { return false }

// healthy runs the health command: it fails while a bad version is installed.
type healthy struct {
	packages *fakePackages
	bad      string
}

func (h healthy) Run(_ context.Context, _ string, args ...string) (sys.Result, error) {
	if args[len(args)-1] == "check" && h.packages.installed["app"] == h.bad {
		return sys.Result{Code: 1, Stderr: "app is down"}, nil
	}
	return sys.Result{}, nil
}

func newEngine(t *testing.T, bad string) (*Engine, *fakePackages) {
	p := &fakePackages{
		installed: map[string]string{"app": "1", "other": "1"},
		pending:   []pkgmgr.Update{update("app", "1", "2", true)},
	}
	c := config.Default()
	c.Runtimes = "none" // do not look at the machine that runs the test
	c.HealthCommands = []string{"check"}
	c.HealthSettle, c.HealthTimeout = 0, 0
	return &Engine{Cfg: c, Run: healthy{p, bad}, Packages: p, Store: state.Store{Dir: t.TempDir()}, Log: t.Logf}, p
}

func execute(t *testing.T, e *Engine, force bool) *Report {
	t.Helper()
	rep, err := e.Execute(context.Background(), force)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestExecuteInstalls(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "")
	rep := execute(t, e, false)
	if p.installed["app"] != "2" || len(rep.Changes) != 1 || rep.Failed() != nil {
		t.Errorf("installed %v, report %+v", p.installed, rep)
	}
	history, err := e.Store.History(10)
	if err != nil || len(history) != 1 || history[0].Changes[0] != (pkgmgr.Change{ID: "app", From: "1", To: "2"}) {
		t.Errorf("history = %+v, %v", history, err)
	}
	if execute(t, e, false); p.upgrades != 1 {
		t.Errorf("installed %d times", p.upgrades)
	}
}

func TestExecuteRollsBack(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "2")
	rep := execute(t, e, false)
	if !rep.RolledBack || p.installed["app"] != "1" || rep.Failed() == nil {
		t.Fatalf("installed %v, report %+v", p.installed, rep)
	}
	// The broken version is not tried again.
	rep = execute(t, e, false)
	if p.upgrades != 1 || len(rep.Held) != 1 {
		t.Fatalf("upgrades = %d, report %+v", p.upgrades, rep)
	}
	// The next version is.
	p.pending = []pkgmgr.Update{update("app", "1", "3", true)}
	rep = execute(t, e, false)
	if p.installed["app"] != "3" || rep.Failed() != nil {
		t.Errorf("installed %v, report %+v", p.installed, rep)
	}
}

func TestExecuteWithoutRollback(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "2")
	e.Cfg.Rollback = false
	rep := execute(t, e, false)
	if rep.RolledBack || p.installed["app"] != "2" || rep.Failed() == nil {
		t.Errorf("installed %v, report %+v", p.installed, rep)
	}
}

// A check that failed before the update must not cause a rollback.
func TestExecuteIgnoresOldFailures(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "1")
	e.Run = alwaysDown{}
	rep := execute(t, e, false)
	if rep.RolledBack || p.installed["app"] != "2" || rep.Failed() == nil {
		t.Errorf("installed %v, report %+v", p.installed, rep)
	}
}

type alwaysDown struct{}

func (alwaysDown) Run(context.Context, string, ...string) (sys.Result, error) {
	return sys.Result{Code: 1}, nil
}

func TestExecuteNotifyMode(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "")
	e.Cfg.Mode = "notify"
	rep := execute(t, e, false)
	if p.upgrades != 0 || len(rep.Pending) != 1 {
		t.Errorf("upgrades = %d, report %+v", p.upgrades, rep)
	}
}

func TestExecuteSurvivesBrokenRepository(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "")
	p.refresh = errors.New("mirror is down")
	rep := execute(t, e, false)
	if p.installed["app"] != "2" || rep.Failed() == nil {
		t.Errorf("installed %v, report %+v", p.installed, rep)
	}
}

func TestExecuteFailedPreHook(t *testing.T) {
	t.Parallel()
	e, p := newEngine(t, "")
	e.Run = alwaysDown{}
	e.Cfg.PreHook = "backup"
	if rep := execute(t, e, false); p.upgrades != 0 || rep.Failed() == nil {
		t.Errorf("upgrades = %d, report %+v", p.upgrades, rep)
	}
}

// Open issues are announced once, not every hour.
func TestAnnouncements(t *testing.T) {
	t.Parallel()
	var messages []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Error(err)
		}
		messages = append(messages, m.Text)
	}))
	defer srv.Close()

	e, _ := newEngine(t, "2")
	e.Cfg.WebhookURL = srv.URL
	for range 4 {
		execute(t, e, false)
	}
	if len(messages) != 2 {
		t.Fatalf("got %d messages: %q", len(messages), messages)
	}
	if !strings.Contains(messages[0], "app 1 -> 2") || !strings.Contains(messages[0], "rolled back") || !strings.Contains(messages[1], "Held back") {
		t.Errorf("messages = %q", messages)
	}
}
