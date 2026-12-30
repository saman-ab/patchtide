package upstream

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/saman-ab/patchtide/internal/runtimes"
	"github.com/saman-ab/patchtide/internal/sys"
)

type file struct{ name, body string }

func archive(t *testing.T, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func serve(t *testing.T, docs map[string][]byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		doc, ok := docs[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(doc)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

// cat pretends to run a program by printing its content.
type cat struct{}

func (cat) Run(_ context.Context, name string, _ ...string) (sys.Result, error) {
	b, err := os.ReadFile(name)
	return sys.Result{Stdout: string(b)}, err
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return "(missing)"
	}
	return string(b)
}

func noLeftovers(t *testing.T, dir string) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(dir, ".patchtide-*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
}

func goFixture(t *testing.T, sum func([]byte) string) (*Client, runtimes.Found) {
	pack := archive(t, file{"go/VERSION", "go1.22.9"}, file{"go/bin/go", "go version go1.22.9 linux"})
	list := fmt.Sprintf(`[
	 {"version":"go1.23.4","stable":true,"files":[{"filename":"x","os":"linux","arch":%[1]q,"kind":"archive","sha256":"0"}]},
	 {"version":"go1.22.9","stable":true,"files":[
	  {"filename":"go1.22.9.src.tar.gz","os":"","arch":"","kind":"source","sha256":"0"},
	  {"filename":"go1.22.9.tar.gz","os":"linux","arch":%[1]q,"kind":"archive","sha256":%[2]q}]}]`, runtime.GOARCH, sum(pack))
	base := serve(t, map[string][]byte{"/": []byte(list), "/go1.22.9.tar.gz": pack})

	root := filepath.Join(t.TempDir(), "go")
	put(t, filepath.Join(root, "bin", "go"), "go version go1.22.3 linux")
	put(t, filepath.Join(root, "VERSION"), "go1.22.3")
	put(t, filepath.Join(root, "obsolete"), "x")
	return &Client{Run: cat{}, GoURL: base}, runtimes.Found{
		Runtime: runtimes.ByKey("go"), Key: "go", Version: "1.22.3", Branch: "1.22",
		Path: filepath.Join(root, "bin", "go"), Source: runtimes.SourceGo,
	}
}

func TestGo(t *testing.T) {
	for _, keep := range []bool{true, false} {
		c, f := goFixture(t, digest)
		root := filepath.Dir(filepath.Dir(f.Path))
		r, err := c.Latest(context.Background(), f)
		if err != nil || r == nil || r.Version != "1.22.9" {
			t.Fatalf("Latest = %+v, %v", r, err)
		}
		done, err := c.Install(context.Background(), f, r)
		if err != nil {
			t.Fatal(err)
		}
		if got := read(t, filepath.Join(root, "VERSION")); got != "go1.22.9" {
			t.Errorf("VERSION = %s", got)
		}
		if got := read(t, filepath.Join(root, "obsolete")); got != "(missing)" {
			t.Error("files of the old version must not stay in the tree")
		}
		want := "go1.22.9"
		finish := done.Keep
		if !keep {
			want, finish = "go1.22.3", done.Undo
		}
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		if got := read(t, filepath.Join(root, "VERSION")); got != want {
			t.Errorf("keep = %v: VERSION = %s", keep, got)
		}
		noLeftovers(t, filepath.Dir(root))
	}
}

func TestChecksumMismatch(t *testing.T) {
	c, f := goFixture(t, func([]byte) string { return strings.Repeat("0", 64) })
	r, err := c.Latest(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Install(context.Background(), f, r); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v", err)
	}
	if got := read(t, f.Path); !strings.Contains(got, "1.22.3") {
		t.Errorf("the installation was touched: %s", got)
	}
	noLeftovers(t, filepath.Dir(filepath.Dir(filepath.Dir(f.Path))))
}

func TestCurrentVersionNeedsNothing(t *testing.T) {
	c, f := goFixture(t, digest)
	f.Version = "1.22.9"
	if r, err := c.Latest(context.Background(), f); r != nil || err != nil {
		t.Errorf("Latest = %+v, %v", r, err)
	}
	f.Version, f.Branch = "1.21.1", "1.21" // no longer listed
	if r, err := c.Latest(context.Background(), f); r != nil || err != nil {
		t.Errorf("Latest = %+v, %v", r, err)
	}
}

func TestNode(t *testing.T) {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		t.Skip("no Node.js archive for this architecture")
	}
	dir := "node-v20.12.0-linux-" + arch
	pack := archive(t, file{dir + "/bin/node", "v20.12.0"}, file{dir + "/lib/node_modules/npm/index.js", "new npm"})
	list := fmt.Sprintf(`[
	 {"version":"v22.1.0","files":["linux-%[1]s"],"security":true},
	 {"version":"v20.12.0","files":["linux-%[1]s"],"security":false},
	 {"version":"v20.11.1","files":["linux-%[1]s"],"security":true},
	 {"version":"v20.11.0","files":["linux-%[1]s"],"security":false}]`, arch)
	base := serve(t, map[string][]byte{
		"/index.json":                  []byte(list),
		"/v20.12.0/SHASUMS256.txt":     []byte("00  other\n" + digest(pack) + "  " + dir + ".tar.gz\n"),
		"/v20.12.0/" + dir + ".tar.gz": pack,
	})
	prefix := t.TempDir()
	node, npm := filepath.Join(prefix, "bin", "node"), filepath.Join(prefix, "lib", "node_modules", "npm", "index.js")
	put(t, node, "v20.11.0")
	put(t, npm, "old npm")
	c := &Client{Run: cat{}, NodeURL: base}
	f := runtimes.Found{Runtime: runtimes.ByKey("nodejs"), Key: "nodejs", Version: "20.11.0", Branch: "20", Path: node, Source: runtimes.SourceNode}

	r, err := c.Latest(context.Background(), f)
	if err != nil || r == nil || r.Version != "20.12.0" || !r.Security {
		t.Fatalf("Latest = %+v, %v", r, err)
	}
	done, err := c.Install(context.Background(), f, r)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, node); got != "v20.12.0" {
		t.Errorf("node = %s", got)
	}
	if got := read(t, npm); got != "old npm" {
		t.Errorf("global packages must not change, npm = %s", got)
	}
	if err := done.Undo(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, node); got != "v20.11.0" {
		t.Errorf("after the undo node = %s", got)
	}
	noLeftovers(t, filepath.Dir(node))
}

func TestExtractStaysInside(t *testing.T) {
	dir := t.TempDir()
	pack := filepath.Join(dir, "a.tar.gz")
	if err := os.WriteFile(pack, archive(t, file{"go/../../escaped", "x"}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extract(pack, filepath.Join(dir, "sub"), "go/", ""); err == nil {
		t.Error("an archive that leaves its directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escaped")); err == nil {
		t.Error("a file was written outside the directory")
	}
}
