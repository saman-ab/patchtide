// Package upstream updates Go and Node.js installations that were unpacked from
// the official archives and that no package manager looks after.
package upstream

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/saman-ab/patchtide/internal/runtimes"
	"github.com/saman-ab/patchtide/internal/sys"
	"github.com/saman-ab/patchtide/internal/web"
)

// Release is an official archive.
type Release struct {
	Version  string
	Security bool
	URL      string
	SHA256   string
}

// Client finds and installs releases.
type Client struct {
	Run     sys.Runner
	GoURL   string // empty for the official site
	NodeURL string // empty for the official site
	Musl    bool
}

func or(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

// Latest returns the newest release in the branch of an installation, or nil if
// it is already current.
func (c *Client) Latest(ctx context.Context, f runtimes.Found) (*Release, error) {
	switch f.Source {
	case runtimes.SourceGo:
		return c.latestGo(ctx, f)
	case runtimes.SourceNode:
		return c.latestNode(ctx, f)
	}
	return nil, nil
}

// The go.dev list only contains the supported branches and does not mark
// security releases. Nearly every Go point release has security fixes, so all
// of them count.
func (c *Client) latestGo(ctx context.Context, f runtimes.Found) (*Release, error) {
	base := or(c.GoURL, "https://go.dev/dl/")
	raw, err := web.Get(ctx, base+"?mode=json")
	if err != nil {
		return nil, err
	}
	var list []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
		Files   []struct {
			Name   string `json:"filename"`
			OS     string `json:"os"`
			Arch   string `json:"arch"`
			Kind   string `json:"kind"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("reading the Go release list: %w", err)
	}
	arch := runtime.GOARCH
	if arch == "arm" {
		arch = "armv6l"
	}
	for _, r := range list {
		version := strings.TrimPrefix(r.Version, "go")
		if !r.Stable || f.Runtime.Branch(version) != f.Branch || runtimes.Compare(version, f.Version) <= 0 {
			continue
		}
		for _, file := range r.Files {
			if file.OS == "linux" && file.Arch == arch && file.Kind == "archive" {
				return &Release{Version: version, Security: true, URL: base + file.Name, SHA256: file.SHA256}, nil
			}
		}
	}
	return nil, nil
}

func (c *Client) latestNode(ctx context.Context, f runtimes.Found) (*Release, error) {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64", "ppc64le": "ppc64le", "s390x": "s390x"}[runtime.GOARCH]
	if arch == "" {
		return nil, nil
	}
	platform := "linux-" + arch
	if c.Musl {
		platform += "-musl"
	}
	base := or(c.NodeURL, "https://nodejs.org/dist/")
	raw, err := web.Get(ctx, base+"index.json")
	if err != nil {
		return nil, err
	}
	var list []struct {
		Version  string   `json:"version"`
		Files    []string `json:"files"`
		Security bool     `json:"security"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("reading the Node.js release list: %w", err)
	}
	var best *Release
	security := false
	for _, r := range list {
		version := strings.TrimPrefix(r.Version, "v")
		if strings.Contains(version, "-") || f.Runtime.Branch(version) != f.Branch || runtimes.Compare(version, f.Version) <= 0 {
			continue
		}
		// Every release after a security release contains its fixes.
		security = security || r.Security
		if (best == nil || runtimes.Compare(version, best.Version) > 0) && contains(r.Files, platform) {
			best = &Release{Version: version}
		}
	}
	if best == nil {
		return nil, nil
	}
	best.Security = security
	name := fmt.Sprintf("node-v%s-%s.tar.gz", best.Version, platform)
	best.URL = fmt.Sprintf("%sv%s/%s", base, best.Version, name)
	sums, err := web.Get(ctx, fmt.Sprintf("%sv%s/SHASUMS256.txt", base, best.Version))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(sums), "\n") {
		if w := strings.Fields(line); len(w) == 2 && w[1] == name {
			best.SHA256 = w[0]
			return best, nil
		}
	}
	return nil, fmt.Errorf("no checksum published for %s", name)
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// Installed is a finished replacement that can still be undone.
type Installed struct {
	undo func() error
	keep func() error
}

// Undo puts the old version back.
func (i *Installed) Undo() error { return i.undo() }

// Keep deletes the old version.
func (i *Installed) Keep() error { return i.keep() }

// Install replaces an installation with a release. The new version is unpacked
// next to the old one and has to start before it takes the old one's place.
func (c *Client) Install(ctx context.Context, f runtimes.Found, r *Release) (*Installed, error) {
	binDir := filepath.Dir(f.Path)
	prefix := filepath.Dir(binDir)

	// Go replaces the whole tree. Node.js replaces only the executable: npm and
	// global packages live in the same prefix and must survive.
	target, strip, only := prefix, "go/", ""
	if f.Source == runtimes.SourceNode {
		target, only = f.Path, "bin/node"
		strip = strings.TrimSuffix(path.Base(r.URL), ".tar.gz") + "/"
	}

	stage, err := os.MkdirTemp(filepath.Dir(target), ".patchtide-")
	if err != nil {
		return nil, err
	}
	cleanup := func() error { return os.RemoveAll(stage) }
	fail := func(err error) (*Installed, error) {
		_ = cleanup()
		return nil, err
	}

	archive := filepath.Join(stage, "archive.tar.gz")
	if err := fetch(ctx, r, archive); err != nil {
		return fail(err)
	}
	tree := filepath.Join(stage, "new")
	if err := extract(archive, tree, strip, only); err != nil {
		return fail(fmt.Errorf("unpacking %s: %w", path.Base(r.URL), err))
	}
	if err := os.Remove(archive); err != nil {
		return fail(err)
	}

	args := []string{"version"}
	fresh := tree
	if only != "" {
		args = []string{"--version"}
		fresh = filepath.Join(tree, filepath.FromSlash(only))
	}
	out, err := sys.Output(ctx, c.Run, filepath.Join(tree, "bin", filepath.Base(f.Path)), args...)
	if err != nil {
		return fail(fmt.Errorf("the new version does not start: %w", err))
	}
	if !strings.Contains(out, r.Version) {
		return fail(fmt.Errorf("the archive contains %q instead of %s", strings.TrimSpace(out), r.Version))
	}

	old := filepath.Join(stage, "old")
	if only != "" {
		// Hard link the old file, so that the path never stops existing.
		if err := os.Link(target, old); err != nil {
			return fail(err)
		}
		if err := os.Rename(fresh, target); err != nil {
			return fail(err)
		}
		return &Installed{
			undo: func() error { return errors.Join(os.Rename(old, target), cleanup()) },
			keep: cleanup,
		}, nil
	}
	if err := os.Chmod(fresh, 0o755); err != nil {
		return fail(err)
	}
	if err := os.Rename(target, old); err != nil {
		return fail(err)
	}
	if err := os.Rename(fresh, target); err != nil {
		if back := os.Rename(old, target); back != nil {
			// Do not clean up: the only copy of the old version is in there.
			return nil, fmt.Errorf("%w; the old version is in %s", errors.Join(err, back), old)
		}
		return fail(err)
	}
	return &Installed{
		undo: func() error {
			if err := os.Rename(target, filepath.Join(stage, "rejected")); err != nil {
				return err
			}
			if err := os.Rename(old, target); err != nil {
				return err
			}
			return cleanup()
		},
		keep: cleanup,
	}, nil
}

func fetch(ctx context.Context, r *Release, file string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	if err := web.Download(ctx, r.URL, io.MultiWriter(f, sum)); err != nil {
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); !strings.EqualFold(got, r.SHA256) {
		return fmt.Errorf("checksum mismatch for %s", path.Base(r.URL))
	}
	return f.Close()
}

// extract unpacks files below strip into dir. If only is set, every other file
// is skipped. os.Root keeps a crafted archive from writing outside dir.
func extract(archive, dir, strip, only string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	files := 0
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name, ok := strings.CutPrefix(h.Name, strip)
		name = strings.TrimSuffix(name, "/")
		if !ok || name == "" || (only != "" && name != only) {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}
			if err := write(root, name, mode, tr); err != nil {
				return err
			}
			files++
		default:
			return fmt.Errorf("unexpected entry type for %s", h.Name)
		}
	}
	if files == 0 {
		return errors.New("the archive does not have the expected layout")
	}
	return nil
}

func write(root *os.Root, name string, mode os.FileMode, r io.Reader) error {
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return err
	}
	// The process umask may have removed bits.
	if err := out.Chmod(mode); err != nil && runtime.GOOS == "linux" {
		out.Close()
		return err
	}
	return out.Close()
}
