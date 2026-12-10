package report

import (
	"testing"
	"time"

	"agent-hud/internal/ingest"
)

func TestBuild(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	recs := []ingest.Record{
		{ID: "p1", Kind: ingest.KindPrompt, Time: at(0), Session: "s1", Project: "a"},
		{ID: "m1", Kind: ingest.KindMessage, Time: at(2), Session: "s1", Project: "a", Skill: "tdd", Input: 10, CacheRead: 100, Output: 5},
		{ID: "t1", Kind: ingest.KindTool, Time: at(3), Session: "s1", Project: "a", Name: "Skill", Arg: "tdd"},
		{ID: "t2", Kind: ingest.KindTool, Time: at(3), Session: "s1", Project: "a", Name: "Agent", Arg: "explore"},
		// Subagent time runs in parallel and does not add to active time.
		{ID: "m2", Kind: ingest.KindMessage, Time: at(30), Session: "s1", Project: "a", AgentID: "x", Subagent: "explore", Output: 20},
		// A 20 minute break, then 4 more minutes of work.
		{ID: "m3", Kind: ingest.KindMessage, Time: at(27), Session: "s1", Project: "a", Output: 1},
		{ID: "m4", Kind: ingest.KindMessage, Time: at(23), Session: "s1", Project: "a", Output: 1},
		{ID: "m5", Kind: ingest.KindMessage, Time: at(0), Session: "s2", Project: "b", Output: 1},
	}
	rep := Build(recs, Filter{}, at(35))

	if rep.Active != 7*time.Minute {
		t.Errorf("active = %v, want 7m", rep.Active)
	}
	if rep.Sessions != 2 || rep.Subagents != 1 || rep.Prompts != 1 {
		t.Errorf("sessions %d subagents %d prompts %d, want 2 1 1", rep.Sessions, rep.Subagents, rep.Prompts)
	}
	if got := rep.Usage.Total(); got != 10+100+5+20+1+1+1 {
		t.Errorf("total tokens = %d", got)
	}
	if len(rep.Projects) != 2 || rep.Projects[0].Name != "a" || rep.Projects[0].SubUsage.Output != 20 {
		t.Errorf("projects = %+v", rep.Projects)
	}
	if len(rep.Skills) != 1 || rep.Skills[0].Calls != 1 || rep.Skills[0].Usage.Total() != 115 {
		t.Errorf("skills = %+v", rep.Skills)
	}
	if len(rep.Agents) != 1 || rep.Agents[0].Calls != 1 || rep.Agents[0].Usage.Output != 20 {
		t.Errorf("agents = %+v", rep.Agents)
	}
	if len(rep.Live) != 1 || rep.Live[0].Session != "s1" || rep.Live[0].Subagents != 1 {
		t.Errorf("live = %+v", rep.Live)
	}

	only := Build(recs, Filter{Project: "b", Since: at(-1)}, at(60))
	if only.Usage.Total() != 1 || len(only.Projects) != 1 || len(only.AllProjects) != 2 {
		t.Errorf("filtered report = %+v", only)
	}
}
