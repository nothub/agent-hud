package ingest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Scanner reads new lines from the transcripts under a directory into a Store.
type Scanner struct {
	root        string
	home        string
	offsetsPath string
	store       *Store
	offsets     map[string]int64
}

// NewScanner returns a scanner for the transcripts under root. It remembers
// how far it read each transcript in the file at offsetsPath.
func NewScanner(root, home, offsetsPath string, store *Store) (*Scanner, error) {
	s := &Scanner{root: root, home: home, offsetsPath: offsetsPath, store: store, offsets: map[string]int64{}}
	b, err := os.ReadFile(offsetsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading offsets: %w", err)
	}
	if err := json.Unmarshal(b, &s.offsets); err != nil {
		return nil, fmt.Errorf("decoding offsets: %w", err)
	}
	return s, nil
}

// Run scans now and then every interval until ctx is done.
func (s *Scanner) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		start := time.Now()
		n, err := s.Scan()
		if err != nil {
			slog.Error("scan failed", "err", err)
		} else if n > 0 {
			slog.Info("scanned", "new_records", n, "took", time.Since(start).Round(time.Millisecond))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Scan reads every transcript that grew since the last scan and returns the
// number of new records stored.
func (s *Scanner) Scan() (int, error) {
	total := 0
	present := map[string]bool{}
	err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// A transcript dir can vanish mid-walk when Claude Code prunes it.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		present[path] = true
		n, err := s.scanFile(path)
		total += n
		if err != nil {
			slog.Error("skipping transcript", "err", err)
		}
		return nil
	})
	if err != nil {
		return total, fmt.Errorf("walking %s: %w", s.root, err)
	}
	changed := false
	for p := range s.offsets {
		if !present[p] {
			delete(s.offsets, p)
			changed = true
		}
	}
	if total > 0 || changed {
		return total, s.saveOffsets()
	}
	return total, nil
}

func (s *Scanner) scanFile(path string) (int, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("stat %s: %w", path, err)
	}
	off := s.offsets[path]
	if info.Size() == off {
		return 0, nil
	}
	if info.Size() < off {
		off = 0 // rewritten; the store dedupes what was read before
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("opening %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seeking %s: %w", path, err)
	}

	src := s.fileInfo(path)
	var recs []Record
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		// A line without its newline is still being written; read it next time.
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("reading %s: %w", path, err)
		}
		off += int64(len(line))
		recs = append(recs, src.parse(s.home, line)...)
	}
	n, err := s.store.Add(recs)
	if err != nil {
		return n, err
	}
	s.offsets[path] = off
	return n, nil
}

// fileInfo identifies subagent transcripts, which live at
// <session>/subagents/agent-<id>.jsonl next to an agent-<id>.meta.json.
func (s *Scanner) fileInfo(path string) file {
	if filepath.Base(filepath.Dir(path)) != "subagents" {
		return file{}
	}
	stem := strings.TrimSuffix(path, ".jsonl")
	f := file{agentID: strings.TrimPrefix(filepath.Base(stem), "agent-")}
	var meta struct {
		AgentType string `json:"agentType"`
	}
	if b, err := os.ReadFile(stem + ".meta.json"); err == nil && json.Unmarshal(b, &meta) == nil {
		f.agentType = meta.AgentType
	}
	return f
}

func (s *Scanner) saveOffsets() error {
	b, err := json.Marshal(s.offsets)
	if err != nil {
		return fmt.Errorf("encoding offsets: %w", err)
	}
	tmp := s.offsetsPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("writing offsets: %w", err)
	}
	if err := os.Rename(tmp, s.offsetsPath); err != nil {
		return fmt.Errorf("replacing offsets: %w", err)
	}
	return nil
}
