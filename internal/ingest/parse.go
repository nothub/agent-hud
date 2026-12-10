package ingest

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// transcript is the subset of a transcript line that agent-hud reads.
type transcript struct {
	Type             string    `json:"type"`
	UUID             string    `json:"uuid"`
	Timestamp        time.Time `json:"timestamp"`
	SessionID        string    `json:"sessionId"`
	Cwd              string    `json:"cwd"`
	IsMeta           bool      `json:"isMeta"`
	Effort           string    `json:"effort"`
	AttributionSkill string    `json:"attributionSkill"`
	AttributionAgent string    `json:"attributionAgent"`
	Message          struct {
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
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Text  string `json:"text"`
	Input struct {
		Skill        string `json:"skill"`
		SubagentType string `json:"subagent_type"`
	} `json:"input"`
}

// file describes the transcript a line came from.
type file struct {
	agentID   string // empty for a main session transcript
	agentType string // from the subagent's .meta.json, may be empty
}

var (
	typeAssistant = []byte(`"type":"assistant"`)
	typeUser      = []byte(`"type":"user"`)
	commandRe     = regexp.MustCompile(`<command-name>(/[^<\s]+)</command-name>`)
)

// parse returns the records in one transcript line. A response streamed as
// several content blocks repeats its message ID and usage on every line, so
// callers must dedupe by Record.ID.
func (f file) parse(home string, line []byte) []Record {
	// Most bytes sit in other line types (request blobs, snapshots); skip
	// them before paying for a full decode.
	if !bytes.Contains(line, typeAssistant) && !bytes.Contains(line, typeUser) {
		return nil
	}
	var l transcript
	if err := json.Unmarshal(line, &l); err != nil {
		return nil
	}
	base := Record{
		Time:    l.Timestamp,
		Session: l.SessionID,
		AgentID: f.agentID,
		Project: ProjectOf(home, l.Cwd),
	}
	if f.agentID != "" {
		base.Subagent = firstNonEmpty(f.agentType, l.AttributionAgent, "unknown")
	}

	var out []Record
	switch l.Type {
	case "assistant":
		m := l.Message
		if m.Usage == nil || m.Model == "<synthetic>" {
			return nil
		}
		r := base
		r.ID = firstNonEmpty(m.ID, l.UUID)
		r.Kind = KindMessage
		r.Model = m.Model
		r.Effort = l.Effort
		r.Skill = l.AttributionSkill
		r.Input, r.CacheWrite, r.CacheRead, r.Output = m.Usage.Input, m.Usage.CacheWrite, m.Usage.CacheRead, m.Usage.Output
		out = append(out, r)
		for _, b := range blocks(m.Content) {
			if b.Type != "tool_use" {
				continue
			}
			t := base
			t.ID = b.ID
			t.Kind = KindTool
			t.Name = b.Name
			switch b.Name {
			case "Skill":
				t.Arg = b.Input.Skill
			case "Agent", "Task":
				t.Arg = firstNonEmpty(b.Input.SubagentType, "general-purpose")
			}
			out = append(out, t)
		}
	case "user":
		// A subagent's user turns are its task prompt and tool results.
		if f.agentID != "" || l.IsMeta {
			return nil
		}
		text := userText(l.Message.Content)
		r := base
		r.ID = l.UUID
		if m := commandRe.FindStringSubmatch(text); m != nil {
			r.Kind = KindCommand
			r.Name = m[1]
			out = append(out, r)
		} else if text != "" && !strings.HasPrefix(text, "<") && !strings.HasPrefix(text, "[Request interrupted") {
			r.Kind = KindPrompt
			out = append(out, r)
		}
	}
	return out
}

func blocks(content json.RawMessage) []block {
	var bs []block
	if json.Unmarshal(content, &bs) != nil {
		return nil
	}
	return bs
}

// userText returns the typed text of a user message, or "" for a message
// that carries tool results.
func userText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var sb strings.Builder
	for _, b := range blocks(content) {
		switch b.Type {
		case "tool_result":
			return ""
		case "text":
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
