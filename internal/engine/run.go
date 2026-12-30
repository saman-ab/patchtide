package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/saman-ab/patchtide/internal/config"
	"github.com/saman-ab/patchtide/internal/notify"
	"github.com/saman-ab/patchtide/internal/pkgmgr"
	"github.com/saman-ab/patchtide/internal/runtimes"
	"github.com/saman-ab/patchtide/internal/service"
	"github.com/saman-ab/patchtide/internal/state"
	"github.com/saman-ab/patchtide/internal/sys"
	"github.com/saman-ab/patchtide/internal/upstream"
	"github.com/saman-ab/patchtide/internal/web"
)

// Report describes a finished run.
type Report struct {
	Host         string          `json:"host"`
	Pending      []Item          `json:"pending,omitempty"` // only in notify mode
	Changes      []pkgmgr.Change `json:"changes,omitempty"`
	Rejected     []pkgmgr.Change `json:"rejected,omitempty"` // updates that were rolled back
	Held         []Item          `json:"held,omitempty"`
	Restarted    []string        `json:"restarted,omitempty"`
	NeedsRestart []string        `json:"needs_restart,omitempty"`
	RolledBack   bool            `json:"rolled_back,omitempty"`
	Reboot       bool            `json:"reboot_required,omitempty"`
	Ended        []Ended         `json:"ended,omitempty"`
	Unsafe       []string        `json:"unsafe,omitempty"`
	Problems     []string        `json:"problems,omitempty"`
}

func (r *Report) problem(format string, args ...any) {
	r.Problems = append(r.Problems, fmt.Sprintf(format, args...))
}

// Execute performs a complete run: check, install, verify, report. An error
// means that the run could not take place; problems with single updates are part
// of the report.
func (e *Engine) Execute(ctx context.Context, force bool) (*Report, error) {
	if !force && !e.Cfg.Window.Open(time.Now()) {
		e.Log("outside the update window (%s), nothing to do", e.Cfg.Window)
		return &Report{}, nil
	}
	data, err := e.Store.Load()
	if err != nil {
		return nil, fmt.Errorf("reading the saved state: %w", err)
	}
	host, _ := os.Hostname()
	rep := &Report{Host: host}

	if err := e.Packages.Refresh(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// One broken third-party repository must not stop all other updates.
		rep.problem("refreshing package lists: %v", err)
	}
	rejected := data.Rejected
	if force {
		rejected = nil
	}
	plan, err := e.Plan(ctx, rejected)
	if err != nil {
		return nil, fmt.Errorf("looking for updates: %w", err)
	}
	rep.Held, rep.Ended, rep.Unsafe = plan.Held, plan.Ended, plan.Unsafe
	rep.Problems = append(rep.Problems, plan.Problems...)

	if e.Cfg.Mode == "notify" {
		rep.Pending = plan.Apply
		for _, u := range plan.Upstream {
			rep.Pending = append(rep.Pending, u.Item)
		}
	} else if !plan.Empty() {
		// From here on a signal must not leave half an update behind.
		ctx = context.WithoutCancel(ctx)
		e.apply(ctx, plan, data, rep)
		entry := state.Entry{
			Time: time.Now().UTC().Truncate(time.Second), Changes: rep.Changes,
			Restarted: rep.Restarted, RolledBack: rep.RolledBack, Problems: rep.Problems,
		}
		if err := e.Store.Append(entry); err != nil {
			rep.problem("writing the history: %v", err)
		}
	}

	rep.Reboot = e.Packages.RebootRequired(ctx)
	e.announce(ctx, data, rep)
	data.LastRun = time.Now().UTC().Truncate(time.Second)
	if err := e.Store.Save(data); err != nil {
		return rep, fmt.Errorf("saving the state: %w", err)
	}
	if rep.Reboot && e.Cfg.Reboot == "auto" && e.Cfg.Mode == "apply" && e.Systemd != nil {
		e.Log("rebooting in one minute")
		return rep, e.Systemd.Reboot(ctx)
	}
	return rep, nil
}

// apply installs a plan and rolls it back if it breaks something.
func (e *Engine) apply(ctx context.Context, plan *Plan, data *state.Data, rep *Report) {
	if e.Cfg.PreHook != "" {
		if _, err := sys.Output(ctx, e.Run, "/bin/sh", "-c", e.Cfg.PreHook); err != nil {
			rep.problem("the pre hook failed, nothing was installed: %v", err)
			return
		}
	}
	defer func() {
		if e.Cfg.PostHook != "" {
			if _, err := sys.Output(ctx, e.Run, "/bin/sh", "-c", e.Cfg.PostHook); err != nil {
				rep.problem("the post hook failed: %v", err)
			}
		}
	}()

	before, err := e.Packages.Installed(ctx)
	if err != nil {
		rep.problem("listing packages, nothing was installed: %v", err)
		return
	}
	base := e.baseline(ctx, rep)

	if len(plan.Apply) > 0 {
		e.Log("installing %d package updates", len(plan.Apply))
		e.installPackages(ctx, plan, rep)
	}
	var replaced []replacement
	for _, u := range plan.Upstream {
		e.Log("installing %s %s in %s", u.Name, u.Candidate, u.found.Path)
		done, err := e.Upstream.Install(ctx, u.found, u.release)
		if err != nil {
			rep.problem("updating %s: %v", u.found.Path, err)
			continue
		}
		replaced = append(replaced, replacement{u, done})
	}

	changes := e.changes(ctx, before, replaced, rep)
	for _, item := range plan.Apply {
		if !slices.ContainsFunc(changes, func(c pkgmgr.Change) bool { return c.ID == item.ID }) {
			rep.problem("%s %s was not installed", item.ID, item.Candidate)
		}
	}
	rep.Changes = changes
	if len(changes) == 0 {
		return
	}
	e.restart(ctx, base, rep)

	broken := e.verify(ctx, base)
	if len(broken) == 0 {
		e.keep(replaced, rep)
		for _, c := range changes {
			delete(data.Rejected, c.ID)
		}
		return
	}
	rep.problem("after the update: %s", strings.Join(broken, "; "))
	if !e.Cfg.Rollback {
		e.keep(replaced, rep)
		return
	}
	e.rollback(ctx, before, changes, replaced, base, broken, data, rep)
}

type replacement struct {
	item UpstreamItem
	done *upstream.Installed
}

func (e *Engine) installPackages(ctx context.Context, plan *Plan, rep *Report) {
	updates, held := make([]pkgmgr.Update, len(plan.Apply)), make([]pkgmgr.Update, 0, len(plan.Held))
	for i, item := range plan.Apply {
		updates[i] = item.Update
	}
	for _, item := range plan.Held {
		if item.ID != item.Name && strings.HasPrefix(item.ID, "/") {
			continue // not a package
		}
		held = append(held, item.Update)
	}
	if e.Cfg.Rollback {
		missing, err := e.Packages.SaveRollback(ctx, updates)
		if err != nil {
			e.Log("saving packages for a rollback: %v", err)
		}
		if len(missing) > 0 {
			e.Log("no old version to roll back to: %s", strings.Join(missing, " "))
		}
	}
	if err := e.Packages.Upgrade(ctx, updates, held); err != nil {
		rep.problem("installing packages: %v", err)
	}
}

func (e *Engine) changes(ctx context.Context, before map[string]string, replaced []replacement, rep *Report) []pkgmgr.Change {
	after, err := e.Packages.Installed(ctx)
	if err != nil {
		rep.problem("listing packages: %v", err)
		after = before
	}
	changes := pkgmgr.Diff(before, after)
	for _, r := range replaced {
		changes = append(changes, pkgmgr.Change{ID: r.item.ID, From: r.item.Current, To: r.item.Candidate})
	}
	return changes
}

func (e *Engine) keep(replaced []replacement, rep *Report) {
	for _, r := range replaced {
		if err := r.done.Keep(); err != nil {
			rep.problem("removing the old %s: %v", r.item.Name, err)
		}
	}
}

func (e *Engine) rollback(ctx context.Context, before map[string]string, changes []pkgmgr.Change, replaced []replacement, base *baseline, broken []string, data *state.Data, rep *Report) {
	e.Log("rolling back: %s", strings.Join(broken, "; "))
	base.stale = nil // everything that runs the rejected version has to restart
	for _, r := range replaced {
		if err := r.done.Undo(); err != nil {
			rep.problem("rolling back %s: %v", r.item.ID, err)
			continue
		}
		rep.reject(data, pkgmgr.Change{ID: r.item.ID, From: r.item.Current, To: r.item.Candidate})
	}
	packages := changes[:len(changes)-len(replaced)]
	if len(packages) > 0 {
		if err := e.Packages.Restore(ctx, packages); err != nil {
			rep.problem("rolling back packages: %v", err)
		}
		after, err := e.Packages.Installed(ctx)
		if err != nil {
			rep.problem("listing packages: %v", err)
			return
		}
		for _, c := range packages {
			if c.From != "" && after[c.ID] == before[c.ID] {
				rep.reject(data, c)
			}
		}
		rep.Changes = pkgmgr.Diff(before, after)
	} else {
		rep.Changes = nil
	}
	if !rep.RolledBack {
		return
	}
	e.restart(ctx, base, rep)
	if e.Systemd != nil {
		for _, b := range broken {
			unit, _, _ := strings.Cut(b, " ")
			if strings.HasSuffix(unit, ".service") && !service.Protected(unit) {
				// The unit is down, so a failure is visible in the next check.
				_ = e.Systemd.Revive(ctx, unit)
			}
		}
	}
	if still := e.verify(ctx, base); len(still) > 0 {
		rep.problem("still broken after the rollback, so the update may not be the cause: %s", strings.Join(still, "; "))
	}
}

// reject remembers an update that was rolled back.
func (r *Report) reject(data *state.Data, c pkgmgr.Change) {
	r.RolledBack = true
	r.Rejected = append(r.Rejected, c)
	data.Rejected[c.ID] = c.To
}

// baseline is the condition of the server before the update.
type baseline struct {
	units    map[string]service.State
	stale    []string
	commands []string
	urls     []string
}

// baseline records what works now. A check that already fails says nothing about
// the update, so it is left out.
func (e *Engine) baseline(ctx context.Context, rep *Report) *baseline {
	b := &baseline{}
	if e.Systemd != nil {
		units, err := e.Systemd.Units(ctx)
		if err != nil {
			rep.problem("reading service states: %v", err)
		}
		b.units = units
		b.stale = service.Stale("/proc")
	}
	for _, c := range e.Cfg.HealthCommands {
		if err := e.checkCommand(ctx, c); err != nil {
			rep.problem("health command already failed before the update: %v", err)
			continue
		}
		b.commands = append(b.commands, c)
	}
	for _, u := range e.Cfg.HealthURLs {
		if _, err := web.Get(ctx, u); err != nil {
			rep.problem("health URL already failed before the update: %v", err)
			continue
		}
		b.urls = append(b.urls, u)
	}
	return b
}

func (e *Engine) checkCommand(ctx context.Context, command string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if _, err := sys.Output(ctx, e.Run, "/bin/sh", "-c", command); err != nil {
		return fmt.Errorf("%q: %w", command, err)
	}
	return nil
}

// verify returns what worked before the update and does not work now. Services
// get time to start before a failure counts.
func (e *Engine) verify(ctx context.Context, base *baseline) []string {
	if e.Systemd == nil && len(base.commands)+len(base.urls) == 0 {
		return nil
	}
	deadline := time.Now().Add(e.Cfg.HealthTimeout)
	for {
		var early, late map[string]service.State
		var err error
		if e.Systemd != nil {
			early, err = e.Systemd.Units(ctx)
		}
		time.Sleep(max(e.Cfg.HealthSettle, time.Second))
		if e.Systemd != nil && err == nil {
			late, err = e.Systemd.Units(ctx)
		}
		var broken []string
		if err != nil {
			broken = append(broken, "service states cannot be read: "+err.Error())
		} else {
			broken = service.Broken(base.units, early, late)
		}
		for _, c := range base.commands {
			if err := e.checkCommand(ctx, c); err != nil {
				broken = append(broken, "health command "+err.Error())
			}
		}
		for _, u := range base.urls {
			if _, err := web.Get(ctx, u); err != nil {
				broken = append(broken, "health URL "+err.Error())
			}
		}
		if len(broken) == 0 || time.Now().After(deadline) {
			return broken
		}
	}
}

// restart restarts the services that run replaced code since the update.
func (e *Engine) restart(ctx context.Context, base *baseline, rep *Report) {
	if e.Systemd == nil {
		return
	}
	self := service.Self()
	for _, unit := range service.Stale("/proc") {
		if slices.Contains(base.stale, unit) {
			continue
		}
		if e.Cfg.Restart != "auto" || unit == self || service.Protected(unit) || config.MatchAny(e.Cfg.NeverRestart, unit) {
			if !slices.Contains(rep.NeedsRestart, unit) {
				rep.NeedsRestart = append(rep.NeedsRestart, unit)
			}
			continue
		}
		e.Log("restarting %s", unit)
		if err := e.Systemd.Restart(ctx, unit); err != nil {
			e.Log("restarting %s: %v", unit, err) // verify decides what this means
		}
		if !slices.Contains(rep.Restarted, unit) {
			rep.Restarted = append(rep.Restarted, unit)
		}
	}
}

// announce sends the report if there is news. Open issues that were reported
// before are repeated once a day instead of every hour.
func (e *Engine) announce(ctx context.Context, data *state.Data, rep *Report) {
	digest := rep.openIssues()
	news := len(rep.Changes) > 0 || rep.RolledBack ||
		digest != "" && (digest != data.Notice || time.Since(data.NoticeTime) > 24*time.Hour)
	if !news {
		data.Notice = digest
		return
	}
	if notify.Enabled(e.Cfg) {
		if err := notify.Send(ctx, e.Cfg, rep.Text(), rep); err != nil {
			rep.problem("%v", err)
			return // try again in the next run
		}
	}
	data.Notice, data.NoticeTime = digest, time.Now().UTC().Truncate(time.Second)
}

func (r *Report) openIssues() string {
	var issues []string
	add := func(kind string, items ...string) {
		for _, i := range items {
			issues = append(issues, kind+i)
		}
	}
	for _, i := range slices.Concat(r.Pending, r.Held) {
		add("update ", i.ID+" "+i.Candidate+" "+i.Reason)
	}
	for _, i := range r.Ended {
		add("eol ", i.String())
	}
	add("problem ", r.Problems...)
	add("restart ", r.NeedsRestart...)
	add("unsafe ", r.Unsafe...)
	if r.Reboot {
		add("reboot", "")
	}
	if len(issues) == 0 {
		return ""
	}
	slices.Sort(issues)
	sum := sha256.Sum256([]byte(strings.Join(issues, "\n")))
	return hex.EncodeToString(sum[:8])
}

// Text formats the report for people.
func (r *Report) Text() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	switch {
	case r.RolledBack:
		line("patchtide on %s: update rolled back", r.Host)
	case len(r.Problems) > 0:
		line("patchtide on %s: attention needed", r.Host)
	case len(r.Changes) > 0:
		line("patchtide on %s: %d packages changed", r.Host, len(r.Changes))
	case len(r.Pending) > 0:
		line("patchtide on %s: %d updates available", r.Host, len(r.Pending))
	default:
		line("patchtide on %s", r.Host)
	}
	section := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		line("\n%s:", title)
		for _, i := range items {
			line("- %s", i)
		}
	}
	section("Problems", r.Problems)
	section("Rolled back", describe(r.Rejected, pkgmgr.Change.String))
	section("Changed", describe(r.Changes, pkgmgr.Change.String))
	section("Available", describe(r.Pending, Item.String))
	section("Held back", describe(r.Held, Item.String))
	section("Restarted", r.Restarted)
	section("Restart these yourself, they still run old code", r.NeedsRestart)
	section("Not safe to update, only root may be able to change these files", r.Unsafe)
	section("End of life", describe(r.Ended, Ended.String))
	if r.Reboot {
		line("\nA reboot is required to finish the updates.")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (i Item) String() string {
	s := i.ID + " " + i.Current + " -> " + i.Candidate
	if i.Security {
		s += " [security]"
	}
	if i.Reason != "" {
		s += ": " + i.Reason
	}
	return s
}

func describe[T any](items []T, f func(T) string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = f(item)
	}
	return out
}

// Failed turns the problems of a report into an error for the exit status.
func (r *Report) Failed() error {
	if len(r.Problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(r.Problems, "\n"))
}

// EndedBranches looks up which of the found runtimes are past their end of life.
func (e *Engine) EndedBranches(ctx context.Context, found []runtimes.Found) map[string]string {
	ended := map[string]string{}
	for _, f := range found {
		if f.Runtime.EOLProduct == "" {
			continue
		}
		st, ok, err := e.EOL.Lookup(ctx, f.Runtime.EOLProduct, f.Branch)
		switch {
		case err != nil:
			e.Log("cannot check end-of-life dates for %s: %v", f.Runtime.Label, err)
		case ok && st.Ended:
			ended[f.Path] = "ended " + st.Date
		case ok && st.Date != "":
			ended[f.Path] = "until " + st.Date
		}
	}
	return ended
}
