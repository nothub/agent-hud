// Package live tails one session's transcripts and turns new lines into
// events for the live view.
package live

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// MainAgent is the agent ID of a session's main thread.
const MainAgent = "main"

// Event is one thing that happened in a session.
type Event struct {
	Type    string    `json:"type"` // agent, agent_done, tool_start, tool_end, message, thinking, prompt, usage
	T       time.Time `json:"t"`
	Agent   string    `json:"agent"`
	Parent  string    `json:"parent,omitempty"` // agent: the spawning agent
	ID      string    `json:"id,omitempty"`     // tool_start, tool_end: tool use ID; agent: spawning tool use ID
	Name    string    `json:"name,omitempty"`   // tool name or agent type
	Label   string    `json:"label,omitempty"`  // tool input summary, task description, or text
	Error   bool      `json:"error,omitempty"`
	Model   string    `json:"model,omitempty"`
	Context int64     `json:"context,omitempty"` // tokens the response read as context
	Output  int64     `json:"output,omitempty"`
}

var (
	typeAssistant = []byte(`"type":"assistant"`)
	typeUser      = []byte(`"type":"user"`)
)

var sessionIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Session tails the transcripts of one session.
type Session struct {
	ID      string
	Cwd     string
	mainDir string // <project dir>/<session id>
	tails   map[string]*tail
	agents  map[string]*agent
	seen    map[string]bool // message IDs, repeated once per content block
	started bool            // main agent event sent
}

type tail struct {
	agent string
	off   int64
}

type agent struct {
	metaPath      string
	started, done bool
}

// ErrNotFound reports a session without a transcript.
var ErrNotFound = errors.New("session not found")

// Open finds the transcript of session id under root.
func Open(root, id string) (*Session, error) {
	if !sessionIDRe.MatchString(id) {
		return nil, ErrNotFound
	}
	matches, err := filepath.Glob(filepath.Join(root, "*", id+".jsonl"))
	if err != nil {
		return nil, fmt.Errorf("finding session: %w", err)
	}
	if len(matches) == 0 {
		return nil, ErrNotFound
	}
	main := matches[0]
	return &Session{
		ID:      id,
		mainDir: strings.TrimSuffix(main, ".jsonl"),
		tails:   map[string]*tail{main: {agent: MainAgent}},
		agents:  map[string]*agent{},
		seen:    map[string]bool{},
	}, nil
}

// Poll returns the events written since the last poll, ordered by time.
func (s *Session) Poll() ([]Event, error) {
	var evs []Event
	main, err := s.read(s.mainPath())
	if err != nil {
		return nil, err
	}
	if !s.started {
		s.started = true
		evs = append(evs, Event{Type: "agent", T: earliest(main), Agent: MainAgent, Name: "main", Label: s.Cwd})
	}
	evs = append(evs, main...)

	subs, err := filepath.Glob(filepath.Join(s.mainDir, "subagents", "agent-*.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("listing subagents: %w", err)
	}
	for _, path := range subs {
		stem := strings.TrimSuffix(path, ".jsonl")
		id := strings.TrimPrefix(filepath.Base(stem), "agent-")
		a := s.agents[id]
		if a == nil {
			a = &agent{metaPath: stem + ".meta.json"}
			s.agents[id] = a
			s.tails[path] = &tail{agent: id}
		}
		lines, err := s.read(path)
		if err != nil {
			return nil, err
		}
		if !a.started {
			a.started = true
			m, _ := readMeta(a.metaPath)
			t := earliest(lines)
			parent := m.ParentAgentID
			if parent == "" {
				parent = MainAgent
			}
			evs = append(evs, Event{Type: "agent", T: t, Agent: id, Parent: parent, ID: m.ToolUseID, Name: m.AgentType, Label: m.Description, Model: m.Model})
		}
		evs = append(evs, lines...)
		if !a.done {
			if m, mtime := readMeta(a.metaPath); m.Finished {
				a.done = true
				evs = append(evs, Event{Type: "agent_done", T: mtime, Agent: id})
			}
		}
	}
	slices.SortStableFunc(evs, func(a, b Event) int { return a.T.Compare(b.T) })
	return evs, nil
}

// earliest returns the time of the earliest event, or now when there is
// none. An agent's start event takes this time so that sorting by time keeps
// it ahead of the agent's own events, which transcripts do not always write
// in time order.
func earliest(evs []Event) time.Time {
	if len(evs) == 0 {
		return time.Now()
	}
	t := evs[0].T
	for _, e := range evs[1:] {
		if e.T.Before(t) {
			t = e.T
		}
	}
	return t
}

func (s *Session) mainPath() string { return s.mainDir + ".jsonl" }

type meta struct {
	AgentType     string `json:"agentType"`
	Description   string `json:"description"`
	ToolUseID     string `json:"toolUseId"`
	ParentAgentID string `json:"parentAgentId"`
	Model         string `json:"model"`
	Finished      bool   `json:"finished"`
}

func readMeta(path string) (meta, time.Time) {
	var m meta
	info, err := os.Stat(path)
	if err != nil {
		return m, time.Now()
	}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &m)
	}
	return m, info.ModTime()
}

func (s *Session) read(path string) ([]Event, error) {
	t := s.tails[path]
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("opening transcript: %w", err)
	}
	defer f.Close()
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seeking transcript: %w", err)
	}
	var evs []Event
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			break // a line without its newline is still being written
		}
		if err != nil {
			return nil, fmt.Errorf("reading transcript: %w", err)
		}
		t.off += int64(len(line))
		evs = append(evs, s.parse(t.agent, line)...)
	}
	return evs, nil
}

type line struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Cwd       string    `json:"cwd"`
	IsMeta    bool      `json:"isMeta"`
	Message   struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Input      int64 `json:"input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			Output     int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type block struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Text      string          `json:"text"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

func (s *Session) parse(agent string, b []byte) []Event {
	// Skip request blobs and snapshots before paying for a full decode.
	if !bytes.Contains(b, typeAssistant) && !bytes.Contains(b, typeUser) {
		return nil
	}
	var l line
	if json.Unmarshal(b, &l) != nil || (l.Type != "assistant" && l.Type != "user") {
		return nil
	}
	if s.Cwd == "" && agent == MainAgent {
		s.Cwd = l.Cwd
	}
	ev := Event{T: l.Timestamp, Agent: agent}
	var out []Event
	var blocks []block
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		var text string
		if json.Unmarshal(l.Message.Content, &text) == nil && l.Type == "user" && agent == MainAgent && !l.IsMeta && isTyped(text) {
			e := ev
			e.Type, e.Label = "prompt", short(text, 200)
			out = append(out, e)
		}
		return out
	}

	if l.Type == "assistant" {
		m := l.Message
		if m.Usage != nil && m.Model != "<synthetic>" && !s.seen[m.ID] {
			s.seen[m.ID] = true
			e := ev
			e.Type, e.Model = "usage", m.Model
			e.Context = m.Usage.Input + m.Usage.CacheWrite + m.Usage.CacheRead
			e.Output = m.Usage.Output
			out = append(out, e)
		}
		for _, bl := range blocks {
			e := ev
			switch bl.Type {
			case "tool_use":
				e.Type, e.ID, e.Name, e.Label = "tool_start", bl.ID, bl.Name, summarize(bl.Input)
			case "text":
				if strings.TrimSpace(bl.Text) == "" {
					continue
				}
				e.Type, e.Label = "message", short(bl.Text, 280)
			case "thinking":
				e.Type = "thinking"
			default:
				continue
			}
			out = append(out, e)
		}
		return out
	}

	for _, bl := range blocks {
		e := ev
		switch {
		case bl.Type == "tool_result":
			e.Type, e.ID, e.Error = "tool_end", bl.ToolUseID, bl.IsError
		case bl.Type == "text" && agent == MainAgent && !l.IsMeta && isTyped(bl.Text):
			e.Type, e.Label = "prompt", short(bl.Text, 200)
		default:
			continue
		}
		out = append(out, e)
	}
	return out
}

func isTyped(text string) bool {
	return text != "" && !strings.HasPrefix(text, "<") && !strings.HasPrefix(text, "[Request interrupted")
}

// summarize picks the input field that best says what a tool call does.
func summarize(input json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return ""
	}
	for _, k := range []string{"description", "command", "file_path", "pattern", "skill", "url", "query", "path", "prompt"} {
		v, ok := m[k].(string)
		if !ok || v == "" {
			continue
		}
		if k == "file_path" || k == "path" {
			v = filepath.Base(v)
		}
		return short(v, 80)
	}
	return ""
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
