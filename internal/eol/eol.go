// Package eol looks up end-of-life dates on endoflife.date.
package eol

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/saman-ab/patchtide/internal/web"
)

const maxAge = 24 * time.Hour

// Status describes a release branch.
type Status struct {
	Ended  bool   `json:"ended"`
	Date   string `json:"date,omitempty"` // YYYY-MM-DD, if known
	Latest string `json:"latest,omitempty"`
}

// Client caches answers on disk, so that an hourly run asks once a day.
type Client struct {
	Dir     string // cache directory
	BaseURL string // empty for the public service
}

type document struct {
	Result struct {
		Releases []struct {
			Name    string `json:"name"`
			IsEOL   bool   `json:"isEol"`
			EOLFrom string `json:"eolFrom"`
			Latest  *struct {
				Name string `json:"name"`
			} `json:"latest"`
		} `json:"releases"`
	} `json:"result"`
}

// Lookup returns the status of a branch. ok is false if the service does not
// know the branch.
func (c *Client) Lookup(ctx context.Context, product, branch string) (st Status, ok bool, err error) {
	raw, err := c.fetch(ctx, product)
	if err != nil {
		return st, false, err
	}
	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return st, false, err
	}
	for _, name := range []string{branch, strings.TrimSuffix(branch, ".0")} {
		for _, r := range doc.Result.Releases {
			if r.Name != name {
				continue
			}
			st = Status{Ended: r.IsEOL, Date: r.EOLFrom}
			if r.Latest != nil {
				st.Latest = r.Latest.Name
			}
			return st, true, nil
		}
	}
	return st, false, nil
}

func (c *Client) fetch(ctx context.Context, product string) ([]byte, error) {
	file := filepath.Join(c.Dir, product+".json")
	info, statErr := os.Stat(file)
	if statErr == nil && time.Since(info.ModTime()) < maxAge {
		if raw, err := os.ReadFile(file); err == nil && json.Valid(raw) {
			return raw, nil
		}
	}
	base := c.BaseURL
	if base == "" {
		base = "https://endoflife.date/api/v1/products/"
	}
	raw, err := web.Get(ctx, base+product+"/")
	if err != nil {
		if old, readErr := os.ReadFile(file); readErr == nil && json.Valid(old) {
			return old, nil // an outdated answer is better than none
		}
		return nil, err
	}
	// Without root the cache is not writable. The lookup still works.
	if os.MkdirAll(c.Dir, 0o755) == nil {
		_ = os.WriteFile(file, raw, 0o644)
	}
	return raw, nil
}
