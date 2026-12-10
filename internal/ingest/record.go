// Package ingest turns Claude Code transcripts into compact usage records.
package ingest

import (
	"strings"
	"time"
)

// Record kinds.
const (
	KindMessage = "msg"    // one API response, carries token usage
	KindTool    = "tool"   // one tool call
	KindCommand = "cmd"    // one slash command typed by the user
	KindPrompt  = "prompt" // one prompt typed by the user
)

// Record is one usage event. Records are immutable once stored.
type Record struct {
	ID       string    `json:"id"`
	Kind     string    `json:"k"`
	Time     time.Time `json:"t"`
	Session  string    `json:"s"`
	AgentID  string    `json:"ag,omitempty"` // subagent instance; empty on the main thread
	Subagent string    `json:"sa,omitempty"` // subagent type; empty on the main thread
	Project  string    `json:"p"`
	Name     string    `json:"n,omitempty"` // tool or command name
	Arg      string    `json:"a,omitempty"` // skill name for Skill, subagent type for Agent
	Model    string    `json:"m,omitempty"`
	Effort   string    `json:"e,omitempty"`
	Skill    string    `json:"sk,omitempty"` // skill the message's tokens are attributed to

	Input      int64 `json:"in,omitempty"`
	CacheWrite int64 `json:"cw,omitempty"`
	CacheRead  int64 `json:"cr,omitempty"`
	Output     int64 `json:"out,omitempty"`
}

// ProjectOf maps a working directory to a project name, following the
// ~/workspaces/<ws>/repos/<project> and ~/projects/<project> layouts.
func ProjectOf(home, cwd string) string {
	if cwd == "" {
		return "unknown"
	}
	if cwd == home {
		return "~"
	}
	rel, ok := strings.CutPrefix(cwd, home+"/")
	if !ok {
		return cwd
	}
	p := strings.Split(rel, "/")
	switch {
	case p[0] == "workspaces" && len(p) >= 4 && p[2] == "repos":
		return p[1] + "/" + p[3]
	case p[0] == "workspaces" && len(p) >= 2:
		return p[1]
	case p[0] == "projects" && len(p) >= 2:
		return p[1]
	case p[0] == "tmp":
		return "tmp"
	}
	return "~/" + rel
}
