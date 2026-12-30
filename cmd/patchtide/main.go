// Command patchtide keeps language runtimes and system packages on their latest
// security release.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"text/tabwriter"

	"github.com/saman-ab/patchtide/internal/config"
	"github.com/saman-ab/patchtide/internal/engine"
	"github.com/saman-ab/patchtide/internal/eol"
	"github.com/saman-ab/patchtide/internal/notify"
	"github.com/saman-ab/patchtide/internal/pkgmgr"
	"github.com/saman-ab/patchtide/internal/service"
	"github.com/saman-ab/patchtide/internal/state"
	"github.com/saman-ab/patchtide/internal/sys"
	"github.com/saman-ab/patchtide/internal/upstream"
	"github.com/saman-ab/patchtide/internal/web"
)

// version is set by the release build.
var version = "dev"

const (
	stateDir = "/var/lib/patchtide"
	cacheDir = "/var/cache/patchtide"
	lockFile = "/run/patchtide.lock"
)

const usage = `patchtide keeps language runtimes and system packages patched.

Usage: patchtide <command> [flags]

Commands:
  scan          list installed language runtimes and their support status
  check         show what a run would install, without changing anything
  run           install updates, restart services, verify, roll back on failure
  history       show past updates
  test-config   validate the configuration file
  test-notify   send a test message to every configured destination
  version       print the version

Flags:
  -config FILE  configuration file (default ` + config.DefaultPath + `)
  -json         machine readable output (scan, check, history)
  -force        run: ignore the update window and earlier rollbacks
  -n COUNT      history: number of entries (default 20)

check exits with 0 when everything is current and with 100 when updates wait.
`

// errPending makes check exit with status 100, like dnf check-update.
var errPending = errors.New("updates are pending")

func main() {
	err := run(os.Args[1:])
	switch {
	case err == nil:
	case errors.Is(err, errPending):
		os.Exit(100)
	default:
		fmt.Fprintln(os.Stderr, "patchtide:", err)
		os.Exit(1)
	}
}

func logf(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	configPath := flags.String("config", config.DefaultPath, "")
	asJSON := flags.Bool("json", false, "")
	force := flags.Bool("force", false, "")
	count := flags.Int("n", 20, "")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	web.UserAgent = "patchtide/" + version
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root := os.Geteuid() == 0
	store := state.Store{Dir: stateDir}

	switch command {
	case "version", "--version", "-v":
		fmt.Println("patchtide", version)
		return nil
	case "history":
		return history(store, *count, *asJSON)
	case "scan", "check", "run", "test-config", "test-notify":
	default:
		return fmt.Errorf("unknown command %q, see patchtide help", command)
	}

	cfg, err := loadConfig(*configPath, root)
	if err != nil {
		return err
	}
	switch command {
	case "test-config":
		fmt.Printf("configuration is valid\nmode: %s\nupdate window: %s\nruntimes: %s\nsystem packages: %s\n", cfg.Mode, cfg.Window, cfg.Runtimes, cfg.System)
		return nil
	case "test-notify":
		if !notify.Enabled(cfg) {
			return errors.New("no notification destination is configured")
		}
		host, _ := os.Hostname()
		return notify.Send(ctx, cfg, "patchtide on "+host+": test message", nil)
	}

	runner := sys.Exec{}
	packages, err := pkgmgr.Detect(runner, cacheDir)
	if err != nil {
		return err
	}
	musl, _ := filepath.Glob("/lib/ld-musl-*")
	e := &engine.Engine{
		Cfg: cfg, Run: runner, Packages: packages, Store: store, Log: logf,
		EOL:      &eol.Client{Dir: cacheDir + "/eol"},
		Upstream: &upstream.Client{Run: runner, Musl: len(musl) > 0},
	}
	if service.Available() {
		e.Systemd = &service.Systemd{Run: runner}
	}

	switch command {
	case "scan":
		return scan(ctx, e, *asJSON)
	case "check":
		return check(ctx, e, root, *asJSON)
	}

	if !root {
		return errors.New("run needs root")
	}
	release, err := sys.Lock(lockFile)
	if err != nil {
		return err
	}
	defer release()
	rep, err := e.Execute(ctx, *force)
	if err != nil {
		return err
	}
	if rep.Host != "" {
		fmt.Println(rep.Text())
		if len(rep.Changes) == 0 && len(rep.Pending) == 0 {
			fmt.Println("No updates were installed.")
		}
	}
	if rep.Failed() != nil {
		return errors.New("finished with problems, see above")
	}
	return nil
}

func loadConfig(path string, root bool) (*config.Config, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) && path == config.DefaultPath {
			return config.Default(), nil
		}
		return nil, err
	}
	if root {
		// The file contains commands that run as root.
		if err := sys.RootOnly(path); err != nil {
			return nil, fmt.Errorf("refusing to use the configuration: %w", err)
		}
	}
	return config.Load(path)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func scan(ctx context.Context, e *engine.Engine, asJSON bool) error {
	found, _ := e.Scan(ctx) // skipped files are logged
	if asJSON {
		return printJSON(found)
	}
	if len(found) == 0 {
		fmt.Println("No language runtimes found.")
		return nil
	}
	support := e.EndedBranches(ctx, found)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RUNTIME\tVERSION\tUPSTREAM SUPPORT\tSOURCE\tPATH")
	for _, f := range found {
		status := support[f.Path]
		if status == "" {
			status = "-"
		}
		source := f.Source
		if f.Packaged {
			source = e.Packages.Name() + ":" + source
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", f.Runtime.Label, f.Version, status, source, f.Path)
	}
	return w.Flush()
}

func check(ctx context.Context, e *engine.Engine, root, asJSON bool) error {
	if root {
		if err := e.Packages.Refresh(ctx); err != nil {
			logf("refreshing package lists: %v", err)
		}
	} else {
		logf("not root: using the package lists from the last refresh")
	}
	// The state is only readable by root. Without it, earlier rollbacks do not show.
	var rejected map[string]string
	if data, err := e.Store.Load(); err == nil {
		rejected = data.Rejected
	}
	plan, err := e.Plan(ctx, rejected)
	if err != nil {
		return err
	}
	if asJSON {
		if err := printJSON(plan); err != nil {
			return err
		}
	} else {
		printPlan(plan)
	}
	if !plan.Empty() {
		return errPending
	}
	return nil
}

func printPlan(p *engine.Plan) {
	if p.Empty() {
		fmt.Println("Everything is up to date.")
	} else {
		fmt.Println("Would install:")
		for _, i := range p.Apply {
			fmt.Println(" ", i)
		}
		for _, i := range p.Upstream {
			fmt.Println(" ", i)
		}
	}
	if len(p.Held) > 0 {
		fmt.Println("Held back:")
		for _, i := range p.Held {
			fmt.Println(" ", i)
		}
	}
	for _, i := range p.Ended {
		fmt.Println("End of life:", i)
	}
	for _, i := range p.Unsafe {
		fmt.Println("Not safe:", i)
	}
	for _, i := range p.Problems {
		fmt.Println("Problem:", i)
	}
}

func history(store state.Store, n int, asJSON bool) error {
	entries, err := store.History(n)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(entries)
	}
	if len(entries) == 0 {
		fmt.Println("No updates have been installed yet.")
	}
	for _, entry := range entries {
		title := fmt.Sprintf("%d changes", len(entry.Changes))
		if entry.RolledBack {
			title = "rolled back"
		}
		fmt.Printf("%s  %s\n", entry.Time.Local().Format("2006-01-02 15:04"), title)
		for _, c := range entry.Changes {
			fmt.Println(" ", c)
		}
		for _, u := range entry.Restarted {
			fmt.Println("  restarted", u)
		}
		for _, p := range entry.Problems {
			fmt.Println("  problem:", p)
		}
	}
	return nil
}
