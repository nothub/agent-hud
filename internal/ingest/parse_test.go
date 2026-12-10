package ingest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectOf(t *testing.T) {
	for cwd, want := range map[string]string{
		"/home/u/workspaces/game/repos/server/internal/sim": "game/server",
		"/home/u/workspaces/game/work/core":                 "game",
		"/home/u/projects/tool/cmd":                         "tool",
		"/home/u/tmp/tmp.abc":                               "tmp",
		"/home/u/dotfiles":                                  "~/dotfiles",
		"/home/u":                                           "~",
		"/srv/x":                                            "/srv/x",
		"":                                                  "unknown",
	} {
		if got := ProjectOf("/home/u", cwd); got != want {
			t.Errorf("ProjectOf(%q) = %q, want %q", cwd, got, want)
		}
	}
}

const mainTranscript = `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","sessionId":"s1","cwd":"/home/u/projects/tool","message":{"role":"user","content":"fix the bug"}}
{"type":"user","uuid":"u2","timestamp":"2026-12-01T10:00:01Z","sessionId":"s1","cwd":"/home/u/projects/tool","isMeta":true,"message":{"role":"user","content":"<local-command-caveat>x</local-command-caveat>"}}
{"type":"user","uuid":"u3","timestamp":"2026-12-01T10:00:02Z","sessionId":"s1","cwd":"/home/u/projects/tool","message":{"role":"user","content":"<command-message>spec</command-message>\n<command-name>/spec</command-name>\n<command-args>auth</command-args>"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T10:00:05Z","sessionId":"s1","cwd":"/home/u/projects/tool","effort":"high","attributionSkill":"tdd","message":{"model":"claude-opus-5-5","id":"msg_1","content":[{"type":"thinking","thinking":"hm"}],"usage":{"input_tokens":3,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000,"output_tokens":50}}}
{"type":"assistant","uuid":"a2","timestamp":"2026-12-01T10:00:06Z","sessionId":"s1","cwd":"/home/u/projects/tool","effort":"high","attributionSkill":"tdd","message":{"model":"claude-opus-5-5","id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Skill","input":{"skill":"go-development"}},{"type":"tool_use","id":"toolu_2","name":"Agent","input":{"prompt":"x"}}],"usage":{"input_tokens":3,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000,"output_tokens":50}}}
{"type":"user","uuid":"u4","timestamp":"2026-12-01T10:00:07Z","sessionId":"s1","cwd":"/home/u/projects/tool","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}
{"type":"api-request-blob","sessionId":"s1","blob":"{\"type\":\"user\"}"}
{"type":"assistant","uuid":"a3","timestamp":"2026-12-01T10:00:08Z","sessionId":"s1","cwd":"/home/u/projects/tool","message":{"model":"claude-opus-5-5","id":"msg_2","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":5}}}
{"type":"assistant","uuid":"a4","timestamp":"2026-12-01T10:00:09Z","sessionId":"s1","cwd":"/home/u/projects/tool","message":{"model":"claude-opus-5-5","id":"msg_3","content":[{"type":"text","text":"tor`

const subTranscript = `{"type":"user","uuid":"su1","timestamp":"2026-12-01T10:00:06Z","sessionId":"s1","cwd":"/home/u/projects/tool","isSidechain":true,"message":{"role":"user","content":"task prompt"}}
{"type":"assistant","uuid":"sa1","timestamp":"2026-12-01T10:00:07Z","sessionId":"s1","cwd":"/home/u/projects/tool","isSidechain":true,"message":{"model":"claude-sonnet-5-5","id":"msg_s1","content":[{"type":"text","text":"x"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":7}}}
`

func TestScan(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "-home-u-projects-tool", "s1", "subagents")
	must(t, os.MkdirAll(sub, 0o700))
	mainPath := filepath.Join(root, "-home-u-projects-tool", "s1.jsonl")
	must(t, os.WriteFile(mainPath, []byte(mainTranscript), 0o600))
	must(t, os.WriteFile(filepath.Join(sub, "agent-abc.jsonl"), []byte(subTranscript), 0o600))
	must(t, os.WriteFile(filepath.Join(sub, "agent-abc.meta.json"), []byte(`{"agentType":"general-purpose"}`), 0o600))

	data := t.TempDir()
	store, err := OpenStore(filepath.Join(data, "records.jsonl"))
	must(t, err)
	s, err := NewScanner(root, "/home/u", filepath.Join(data, "offsets.json"), store)
	must(t, err)
	_, err = s.Scan()
	must(t, err)

	byID := map[string]Record{}
	for _, r := range store.Records() {
		byID[r.ID] = r
	}
	want := map[string]Record{
		"u1":      {Kind: KindPrompt},
		"u3":      {Kind: KindCommand, Name: "/spec"},
		"msg_1":   {Kind: KindMessage, Model: "claude-opus-5-5", Effort: "high", Skill: "tdd", Input: 3, CacheWrite: 100, CacheRead: 1000, Output: 50},
		"toolu_1": {Kind: KindTool, Name: "Skill", Arg: "go-development"},
		"toolu_2": {Kind: KindTool, Name: "Agent", Arg: "general-purpose"},
		"msg_2":   {Kind: KindMessage, Model: "claude-opus-5-5", Input: 1, Output: 5},
		"msg_s1":  {Kind: KindMessage, Model: "claude-sonnet-5-5", Input: 2, Output: 7, AgentID: "abc", Subagent: "general-purpose"},
	}
	if len(byID) != len(want) {
		t.Errorf("got %d records, want %d: %v", len(byID), len(want), byID)
	}
	for id, w := range want {
		g, ok := byID[id]
		if !ok {
			t.Errorf("missing record %s", id)
			continue
		}
		if g.Project != "tool" || g.Session != "s1" {
			t.Errorf("%s: project %q session %q", id, g.Project, g.Session)
		}
		g.ID, g.Time, g.Project, g.Session = "", w.Time, "", ""
		if g != w {
			t.Errorf("%s:\n got %+v\nwant %+v", id, g, w)
		}
	}

	// Finishing the torn last line yields its record on the next scan, and
	// reopening the store keeps every record exactly once.
	f, err := os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteString(`n"}],"usage":{"input_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":9}}}` + "\n")
	must(t, err)
	must(t, f.Close())
	n, err := s.Scan()
	must(t, err)
	if n != 1 {
		t.Errorf("second scan stored %d records, want 1", n)
	}
	must(t, store.Close())
	reopened, err := OpenStore(filepath.Join(data, "records.jsonl"))
	must(t, err)
	defer reopened.Close()
	if got := len(reopened.Records()); got != len(want)+1 {
		t.Errorf("reopened store has %d records, want %d", got, len(want)+1)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
