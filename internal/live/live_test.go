package live

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sid = "11111111-2222-3333-4444-555555555555"

const mainLines = `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","sessionId":"` + sid + `","cwd":"/w/p","message":{"role":"user","content":"build it"}}
{"type":"assistant","timestamp":"2026-12-01T10:00:01Z","cwd":"/w/p","message":{"model":"claude-opus-5-5","id":"msg_1","content":[{"type":"thinking","thinking":"x"}],"usage":{"input_tokens":1,"cache_creation_input_tokens":10,"cache_read_input_tokens":100,"output_tokens":5}}}
{"type":"assistant","timestamp":"2026-12-01T10:00:02Z","cwd":"/w/p","message":{"model":"claude-opus-5-5","id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/w/p/main.go"}},{"type":"tool_use","id":"toolu_2","name":"Agent","input":{"description":"review","prompt":"x"}}],"usage":{"input_tokens":1,"cache_creation_input_tokens":10,"cache_read_input_tokens":100,"output_tokens":5}}}
{"type":"user","timestamp":"2026-12-01T10:00:03Z","cwd":"/w/p","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":"no"}]}}
`

const subLines = `{"type":"assistant","timestamp":"2026-12-01T10:00:04Z","cwd":"/w/p","message":{"model":"claude-sonnet-5-5","id":"msg_s","content":[{"type":"text","text":"looks fine"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":3}}}
`

func TestPoll(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "-w-p")
	sub := filepath.Join(proj, sid, "subagents")
	must(t, os.MkdirAll(sub, 0o700))
	must(t, os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(mainLines), 0o600))
	must(t, os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(subLines), 0o600))
	metaPath := filepath.Join(sub, "agent-a1.meta.json")
	must(t, os.WriteFile(metaPath, []byte(`{"agentType":"code-reviewer","description":"review","toolUseId":"toolu_2"}`), 0o600))

	if _, err := Open(root, "../etc"); err != ErrNotFound {
		t.Errorf("Open with a bad id: err = %v, want ErrNotFound", err)
	}
	s, err := Open(root, sid)
	must(t, err)
	evs, err := s.Poll()
	must(t, err)

	want := []Event{
		{Type: "agent", Agent: "main", Name: "main", Label: "/w/p"},
		{Type: "prompt", Agent: "main", Label: "build it"},
		{Type: "usage", Agent: "main", Model: "claude-opus-5-5", Context: 111, Output: 5},
		{Type: "thinking", Agent: "main"},
		{Type: "tool_start", Agent: "main", ID: "toolu_1", Name: "Read", Label: "main.go"},
		{Type: "tool_start", Agent: "main", ID: "toolu_2", Name: "Agent", Label: "review", Text: "x"},
		{Type: "tool_end", Agent: "main", ID: "toolu_1", Error: true},
		{Type: "agent", Agent: "a1", Parent: "main", ID: "toolu_2", Name: "code-reviewer", Label: "review"},
		{Type: "usage", Agent: "a1", Model: "claude-sonnet-5-5", Context: 2, Output: 3},
		{Type: "message", Agent: "a1", Label: "looks fine"},
	}
	check(t, evs, want)

	// Nothing new until the subagent finishes.
	evs, err = s.Poll()
	must(t, err)
	check(t, evs, nil)
	must(t, os.WriteFile(metaPath, []byte(`{"agentType":"code-reviewer","finished":true}`), 0o600))
	evs, err = s.Poll()
	must(t, err)
	check(t, evs, []Event{{Type: "agent_done", Agent: "a1"}})
}

func TestTransfers(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "-w-p")
	sub := filepath.Join(proj, sid, "subagents")
	must(t, os.MkdirAll(sub, 0o700))
	main := `{"type":"assistant","timestamp":"2026-12-01T10:00:01Z","cwd":"/w/p","message":{"model":"m","id":"msg_1","content":[{"type":"tool_use","id":"toolu_fg","name":"Agent","input":{"description":"d","prompt":"do the thing"}},{"type":"tool_use","id":"toolu_bg","name":"Agent","input":{"description":"d2","prompt":"in the background"}}]}}
{"type":"assistant","timestamp":"2026-12-01T10:00:02Z","cwd":"/w/p","message":{"model":"m","id":"msg_2","content":[{"type":"tool_use","id":"toolu_sm","name":"SendMessage","input":{"to":"a1","summary":"s","message":"one more thing"}}]}}
{"type":"user","timestamp":"2026-12-01T10:00:03Z","cwd":"/w/p","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_bg","content":[{"type":"text","text":"Async agent launched successfully."}]}]}}
{"type":"user","timestamp":"2026-12-01T10:00:09Z","cwd":"/w/p","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_fg","content":[{"type":"text","text":"done:\nall good"}]}]}}
`
	child := `{"type":"assistant","timestamp":"2026-12-01T10:00:08Z","cwd":"/w/p","message":{"model":"m","id":"msg_c","content":[{"type":"tool_use","id":"toolu_hb","name":"SubagentHandback","input":{"message":"my report"}}]}}
`
	must(t, os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(main), 0o600))
	must(t, os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(child), 0o600))
	must(t, os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"t","toolUseId":"toolu_bg"}`), 0o600))
	s, err := Open(root, sid)
	must(t, err)
	evs, err := s.Poll()
	must(t, err)
	var got []string
	for _, e := range evs {
		if e.Text != "" {
			got = append(got, e.Agent+" "+e.Type+" "+e.ID+" "+e.To+": "+e.Text)
		}
	}
	want := []string{
		"main tool_start toolu_fg : do the thing",
		"main tool_start toolu_bg : in the background",
		"main tool_start toolu_sm a1: one more thing",
		"a1 tool_start toolu_hb : my report",
		"main tool_end toolu_fg : done:\nall good",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("transfers:\n got %q\nwant %q", got, want)
	}
}

func TestAgentEventComesFirst(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "-w-p")
	must(t, os.MkdirAll(proj, 0o700))
	// The second line is older than the first.
	lines := `{"type":"user","timestamp":"2026-12-01T10:00:05Z","cwd":"/w/p","message":{"role":"user","content":"later"}}
{"type":"user","timestamp":"2026-12-01T10:00:01Z","cwd":"/w/p","message":{"role":"user","content":"earlier"}}
`
	must(t, os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(lines), 0o600))
	s, err := Open(root, sid)
	must(t, err)
	evs, err := s.Poll()
	must(t, err)
	if len(evs) != 3 || evs[0].Type != "agent" {
		t.Fatalf("events = %+v, want the agent event first", evs)
	}
}

func check(t *testing.T, got, want []Event) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d:\n%+v", len(got), len(want), got)
	}
	for i := range want {
		g := got[i]
		g.T = want[i].T
		if g != want[i] {
			t.Errorf("event %d:\n got %+v\nwant %+v", i, g, want[i])
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
