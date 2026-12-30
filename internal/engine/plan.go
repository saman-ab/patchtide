// Package engine decides which updates to install, installs them, and undoes
// them if they break a service.
package engine

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/saman-ab/patchtide/internal/config"
	"github.com/saman-ab/patchtide/internal/eol"
	"github.com/saman-ab/patchtide/internal/pkgmgr"
	"github.com/saman-ab/patchtide/internal/runtimes"
	"github.com/saman-ab/patchtide/internal/service"
	"github.com/saman-ab/patchtide/internal/state"
	"github.com/saman-ab/patchtide/internal/sys"
	"github.com/saman-ab/patchtide/internal/upstream"
)

// Engine ties the parts together.
type Engine struct {
	Cfg      *config.Config
	Run      sys.Runner
	Packages pkgmgr.Manager
	Store    state.Store
	EOL      *eol.Client
	Upstream *upstream.Client
	Systemd  *service.Systemd // nil when systemd is not running
	Log      func(format string, args ...any)
}

// Item is one update and the reason it is planned or held back.
type Item struct {
	pkgmgr.Update
	Runtime string `json:"runtime,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// UpstreamItem is an update of an installation without a package.
type UpstreamItem struct {
	Item
	found   runtimes.Found
	release *upstream.Release
}

// Ended is an installed release branch that no longer gets upstream fixes.
type Ended struct {
	Runtime  string `json:"runtime"`
	Branch   string `json:"branch"`
	Date     string `json:"date,omitempty"`
	Packaged bool   `json:"packaged"`
}

func (e Ended) String() string {
	s := fmt.Sprintf("%s %s is no longer supported upstream", e.Runtime, e.Branch)
	if e.Date != "" {
		s += " since " + e.Date
	}
	if e.Packaged {
		s += " (your distribution may still patch it)"
	}
	return s
}

// Plan is the result of a check.
type Plan struct {
	Apply    []Item         `json:"apply"`
	Upstream []UpstreamItem `json:"upstream"`
	Held     []Item         `json:"held"`
	Ended    []Ended        `json:"ended"`
	Unsafe   []string       `json:"unsafe"`
	Problems []string       `json:"problems"`
}

// Empty reports whether there is nothing to install.
func (p *Plan) Empty() bool { return len(p.Apply)+len(p.Upstream) == 0 }

// wantsRuntime reports whether the configuration covers a runtime.
func wantsRuntime(c *config.Config, r *runtimes.Runtime) bool {
	return r != nil && c.Runtimes != "none" && (len(c.Only) == 0 || slices.Contains(c.Only, r.Key))
}

// Select applies the policy to the pending package updates.
func Select(c *config.Config, updates []pkgmgr.Update, rejected map[string]string) (apply, held []Item) {
	for _, u := range updates {
		item := Item{Update: u}
		r, pinned := runtimes.Match(u.Name)
		if r != nil {
			item.Runtime = r.Key
		}
		wanted := u.Security && c.System == "security" || c.System == "all"
		if wantsRuntime(c, r) {
			wanted = wanted || u.Security || c.Runtimes == "all"
		}
		if !wanted {
			continue
		}
		switch {
		case config.MatchAny(c.Exclude, u.Name):
			item.Reason = "excluded in the configuration"
		case rejected[u.ID] == u.Candidate:
			item.Reason = "this version broke a service and was rolled back"
		case r != nil && !pinned && c.BranchUpgrades == "hold" && r.BranchChanged(u.Current, u.Candidate):
			item.Reason = fmt.Sprintf("moves %s from %s to %s", r.Label, r.Branch(u.Current), r.Branch(u.Candidate))
		default:
			apply = append(apply, item)
			continue
		}
		held = append(held, item)
	}
	byID := func(items []Item) {
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	}
	byID(apply)
	byID(held)
	return apply, held
}

// Scan lists the installed runtimes, and those that are not safe to update.
func (e *Engine) Scan(ctx context.Context) (found []runtimes.Found, unsafe []string) {
	return runtimes.Scan(ctx, e.Run, e.Packages.Owner, e.Log)
}

// Plan looks for updates. It changes nothing on the system.
func (e *Engine) Plan(ctx context.Context, rejected map[string]string) (*Plan, error) {
	p := &Plan{}
	updates, err := e.Packages.Pending(ctx)
	if err != nil {
		return nil, err
	}
	p.Apply, p.Held = Select(e.Cfg, updates, rejected)
	if e.Cfg.Runtimes == "none" {
		return p, nil
	}

	found, unsafe := e.Scan(ctx)
	if len(e.Cfg.Upstream) > 0 {
		p.Unsafe = unsafe
	}
	checked := map[string]bool{}
	for _, f := range found {
		if !wantsRuntime(e.Cfg, f.Runtime) {
			continue
		}
		if f.Runtime.EOLProduct != "" && !checked[f.Key+f.Branch] {
			checked[f.Key+f.Branch] = true
			st, ok, err := e.EOL.Lookup(ctx, f.Runtime.EOLProduct, f.Branch)
			if err != nil {
				e.Log("cannot check end-of-life dates for %s: %v", f.Runtime.Label, err)
			} else if ok && st.Ended {
				p.Ended = append(p.Ended, Ended{f.Runtime.Label, f.Branch, st.Date, f.Packaged})
			}
		}
		e.planUpstream(ctx, p, f, rejected)
	}
	return p, nil
}

func (e *Engine) planUpstream(ctx context.Context, p *Plan, f runtimes.Found, rejected map[string]string) {
	if f.Packaged || f.Source == runtimes.SourceUnmanaged || !slices.Contains(e.Cfg.Upstream, f.Key) {
		return
	}
	release, err := e.Upstream.Latest(ctx, f)
	if err != nil {
		p.Problems = append(p.Problems, fmt.Sprintf("cannot check %s for a new %s release: %v", f.Source, f.Runtime.Label, err))
		return
	}
	if release == nil || (e.Cfg.Runtimes == "security" && !release.Security) {
		return
	}
	item := Item{
		Update: pkgmgr.Update{
			Name: f.Key, ID: f.Path,
			Current: f.Version, Candidate: release.Version, Security: release.Security,
		},
		Runtime: f.Key,
	}
	if rejected[item.ID] == item.Candidate {
		item.Reason = "this version broke a service and was rolled back"
		p.Held = append(p.Held, item)
		return
	}
	p.Upstream = append(p.Upstream, UpstreamItem{item, f, release})
}
