// Package state keeps what patchtide has to remember between runs.
package state

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/saman-ab/patchtide/internal/pkgmgr"
)

// Data is the persistent state.
type Data struct {
	LastRun time.Time `json:"last_run"`
	// Rejected maps a package to the version that broke a service. It is not
	// tried again; a newer version is.
	Rejected map[string]string `json:"rejected,omitempty"`
	// Notice is a digest of the last reported open issues.
	Notice     string    `json:"notice,omitempty"`
	NoticeTime time.Time `json:"notice_time,omitzero"`
}

// Store reads and writes files in a directory.
type Store struct {
	Dir string
}

// Load returns the saved state, or an empty one on the first run.
func (s Store) Load() (*Data, error) {
	d := &Data{Rejected: map[string]string{}}
	raw, err := os.ReadFile(filepath.Join(s.Dir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, err
	}
	if d.Rejected == nil {
		d.Rejected = map[string]string{}
	}
	return d, nil
}

// Save replaces the state in one step.
func (s Store) Save(d *Data) error {
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	file := filepath.Join(s.Dir, "state.json")
	if err := os.WriteFile(file+".tmp", append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

// Entry is one line of the history.
type Entry struct {
	Time       time.Time       `json:"time"`
	Changes    []pkgmgr.Change `json:"changes,omitempty"`
	Restarted  []string        `json:"restarted,omitempty"`
	RolledBack bool            `json:"rolled_back,omitempty"`
	Problems   []string        `json:"problems,omitempty"`
}

// Append adds an entry to the history.
func (s Store) Append(e Entry) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// History returns the last n entries, oldest first.
func (s Store) History(n int) ([]Entry, error) {
	f, err := os.Open(filepath.Join(s.Dir, "history.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			entries = append(entries, e)
		}
	}
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	return entries, sc.Err()
}
