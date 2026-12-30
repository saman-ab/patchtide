package runtimes

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/saman-ab/patchtide/internal/sys"
)

// Sources of an installation that no package owns.
const (
	SourceGo        = "go.dev"
	SourceNode      = "nodejs.org"
	SourceUnmanaged = "unmanaged"
)

// Found is an installed runtime.
type Found struct {
	Runtime *Runtime `json:"-"`
	Key     string   `json:"runtime"`
	Version string   `json:"version"`
	Branch  string   `json:"branch"`
	Path    string   `json:"path"`
	// Source is a package name, one of the Source constants, or empty when
	// the owner could not be determined.
	Source string `json:"source"`
	// Packaged is true when the package manager owns the binary.
	Packaged bool `json:"packaged"`
}

// binaryDirs are the places servers keep interpreters. Home directories are
// left out on purpose: root must not run or replace files a user controls.
var binaryDirs = []string{
	"/usr/local/bin", "/usr/bin", "/bin", "/usr/local/go/bin",
	"/opt/*/bin", "/opt/remi/*/root/usr/bin", "/usr/local/lib/nodejs/*/bin",
	"/usr/lib/jvm/*/bin", "/usr/share/dotnet", "/usr/lib/dotnet",
}

// OwnerFunc returns the package that owns a file.
type OwnerFunc func(ctx context.Context, path string) (pkg string, ok bool)

// Scan finds installed runtimes. Problems with single binaries are passed to
// warn and do not stop the scan. unsafe describes Go and Node.js archives that
// would be updated if only root could change them.
func Scan(ctx context.Context, run sys.Runner, owner OwnerFunc, warn func(string, ...any)) (found []Found, unsafe []string) {
	seen := map[string]bool{}
	for _, pattern := range binaryDirs {
		dirs, _ := filepath.Glob(pattern)
		for _, dir := range dirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				r := byBinary(entry.Name())
				if r == nil {
					continue
				}
				path, err := filepath.EvalSymlinks(filepath.Join(dir, entry.Name()))
				if err != nil || seen[path] {
					continue
				}
				seen[path] = true
				if err := sys.RootOnly(path); err != nil {
					warn("skipping %s: %v", path, err)
					if _, packaged := owner(ctx, path); !packaged && upstreamSource(r.Key, path) != SourceUnmanaged {
						unsafe = append(unsafe, path+" is not updated: "+err.Error())
					}
					continue
				}
				if f, ok := inspect(ctx, run, owner, warn, r, path); ok {
					found = append(found, f)
				}
			}
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Key != found[j].Key {
			return found[i].Key < found[j].Key
		}
		return Compare(found[i].Version, found[j].Version) < 0
	})
	return found, unsafe
}

func byBinary(name string) *Runtime {
	for _, r := range All {
		if r.binary.MatchString(name) {
			return r
		}
	}
	return nil
}

func inspect(ctx context.Context, run sys.Runner, owner OwnerFunc, warn func(string, ...any), r *Runtime, path string) (Found, bool) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := run.Run(ctx, path, r.versionArgs...)
	if err != nil {
		warn("skipping %s: %v", path, err)
		return Found{}, false
	}
	m := r.version.FindStringSubmatch(res.Stdout + "\n" + res.Stderr)
	if m == nil {
		// Not an error: Debian's busybox-like stubs and wrapper scripts end here.
		return Found{}, false
	}
	f := Found{Runtime: r, Key: r.Key, Version: m[1], Branch: r.Branch(m[1]), Path: path}
	if pkg, ok := owner(ctx, path); ok {
		f.Source, f.Packaged = pkg, true
	} else {
		f.Source = upstreamSource(r.Key, path)
	}
	return f, true
}

// upstreamSource recognises the directory layout of the official archives.
func upstreamSource(key, path string) string {
	prefix := filepath.Dir(filepath.Dir(path))
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(prefix, rel))
		return err == nil
	}
	switch {
	case key == "go" && exists("VERSION") && exists("src/runtime"):
		return SourceGo
	case key == "nodejs" && exists("include/node/node_version.h") && exists("lib/node_modules/npm"):
		return SourceNode
	}
	return SourceUnmanaged
}
