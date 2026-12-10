package ingest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
)

// Store is an append-only JSON lines file of records, mirrored in memory.
// It outlives the transcripts, which Claude Code prunes.
type Store struct {
	mu   sync.RWMutex
	recs []Record
	seen map[string]struct{}
	f    *os.File
}

// OpenStore loads the records at path and opens it for appending.
func OpenStore(path string) (*Store, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening store: %w", err)
	}
	s := &Store{f: f, seen: map[string]struct{}{}}
	r := bufio.NewReader(f)
	var last byte = '\n'
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			last = line[len(line)-1]
			var rec Record
			// A torn last line from a crash is skipped; its source
			// lines are re-read on the next scan anyway.
			if json.Unmarshal(line, &rec) == nil {
				s.add(rec)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("reading store: %w", err)
		}
	}
	if last != '\n' {
		if _, err := f.Write([]byte{'\n'}); err != nil {
			f.Close()
			return nil, fmt.Errorf("repairing store: %w", err)
		}
	}
	return s, nil
}

func (s *Store) add(r Record) bool {
	if _, ok := s.seen[r.ID]; ok {
		return false
	}
	s.seen[r.ID] = struct{}{}
	s.recs = append(s.recs, r)
	return true
}

// Add stores the records whose IDs are new and returns how many it stored.
func (s *Store) Add(recs []Record) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var buf []byte
	n := 0
	for _, r := range recs {
		if !s.add(r) {
			continue
		}
		b, err := json.Marshal(r)
		if err != nil {
			return n, fmt.Errorf("encoding record: %w", err)
		}
		buf = append(append(buf, b...), '\n')
		n++
	}
	if len(buf) == 0 {
		return 0, nil
	}
	if _, err := s.f.Write(buf); err != nil {
		return n, fmt.Errorf("writing store: %w", err)
	}
	return n, nil
}

// Records returns all records. The caller must not modify them.
func (s *Store) Records() []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// Appends never touch elements below len, so the capped slice stays
	// valid while the store grows.
	return s.recs[:len(s.recs):len(s.recs)]
}

// Close closes the store file.
func (s *Store) Close() error {
	return s.f.Close()
}
