// Package report aggregates usage records into the dashboard's tables.
package report

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"agent-hud/internal/ingest"
)

// Gaps longer than idleGap between two events of a session count as a break,
// not as work.
const idleGap = 5 * time.Minute

// liveWindow is how recent a session's last event must be to count as running.
const liveWindow = 10 * time.Minute

// Usage counts tokens. Input includes cache writes.
type Usage struct {
	Input, CacheRead, Output int64
}

func (u *Usage) add(r ingest.Record) {
	u.Input += r.Input + r.CacheWrite
	u.CacheRead += r.CacheRead
	u.Output += r.Output
}

// Total returns all tokens.
func (u Usage) Total() int64 { return u.Input + u.CacheRead + u.Output }

// Filter selects the records a report covers.
type Filter struct {
	Since   time.Time // zero for all time
	Project string    // empty for all projects
}

// Report is the aggregated view of a filtered record set.
type Report struct {
	Usage                        Usage
	Sessions, Subagents, Prompts int
	Active                       time.Duration
	Days                         []Day
	Projects                     []ProjectRow
	Skills, Agents               []UseRow
	Commands, Tools              []CountRow
	Models                       []ModelRow
	Live                         []LiveRow
	AllProjects                  []string
}

// Day is one day of token totals.
type Day struct {
	Date      time.Time
	Main, Sub int64
}

// Total returns all tokens of the day.
func (d Day) Total() int64 { return d.Main + d.Sub }

// ProjectRow is one project's activity.
type ProjectRow struct {
	Name                         string
	Sessions, Subagents, Prompts int
	Active                       time.Duration
	Usage, SubUsage              Usage
}

// UseRow is one skill or subagent type.
type UseRow struct {
	Name     string
	Calls    int
	Usage    Usage
	Projects []string // where it was used most, most first
}

// CountRow is a name with a count.
type CountRow struct {
	Name  string
	Count int
}

// ModelRow is one model at one effort level.
type ModelRow struct {
	Model, Effort string
	Messages      int
	Usage         Usage
}

// LiveRow is a session with recent activity.
type LiveRow struct {
	Project, Session string
	Last             time.Time
	Subagents        int // subagents active within the live window
}

type use struct {
	calls    int
	usage    Usage
	projects map[string]int
}

func (u *use) touch(project string) {
	if u.projects == nil {
		u.projects = map[string]int{}
	}
	u.projects[project]++
}

type proj struct {
	row       ProjectRow
	sessions  map[string]bool
	subagents map[string]bool
}

// Build aggregates recs under f. Live sessions ignore f.
func Build(recs []ingest.Record, f Filter, now time.Time) Report {
	var rep Report
	sessions := map[string]bool{}
	subagents := map[string]bool{}
	projects := map[string]*proj{}
	skills := map[string]*use{}
	agents := map[string]*use{}
	commands := map[string]int{}
	tools := map[string]int{}
	type modelKey struct{ model, effort string }
	models := map[modelKey]*ModelRow{}
	days := map[time.Time]*Day{}
	timeline := map[string][]ingest.Record{}
	allProjects := map[string]bool{}
	live := map[string]*LiveRow{}
	liveAgents := map[string]map[string]bool{}

	getUse := func(m map[string]*use, k string) *use {
		u := m[k]
		if u == nil {
			u = &use{}
			m[k] = u
		}
		return u
	}

	for _, r := range recs {
		allProjects[r.Project] = true
		if now.Sub(r.Time) <= liveWindow {
			l := live[r.Session]
			if l == nil {
				l = &LiveRow{Session: r.Session}
				live[r.Session] = l
				liveAgents[r.Session] = map[string]bool{}
			}
			if r.Time.After(l.Last) {
				l.Last = r.Time
			}
			if r.AgentID == "" || l.Project == "" {
				l.Project = r.Project
			}
			if r.AgentID != "" {
				liveAgents[r.Session][r.AgentID] = true
			}
		}

		if r.Time.Before(f.Since) || (f.Project != "" && r.Project != f.Project) {
			continue
		}
		p := projects[r.Project]
		if p == nil {
			p = &proj{row: ProjectRow{Name: r.Project}, sessions: map[string]bool{}, subagents: map[string]bool{}}
			projects[r.Project] = p
		}
		sessions[r.Session] = true
		p.sessions[r.Session] = true
		if r.AgentID != "" {
			subagents[r.AgentID] = true
			p.subagents[r.AgentID] = true
		} else {
			timeline[r.Session] = append(timeline[r.Session], r)
		}

		switch r.Kind {
		case ingest.KindMessage:
			rep.Usage.add(r)
			p.row.Usage.add(r)
			y, m, d := r.Time.Local().Date()
			day := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
			dd := days[day]
			if dd == nil {
				dd = &Day{Date: day}
				days[day] = dd
			}
			var u Usage
			u.add(r)
			if r.AgentID != "" {
				p.row.SubUsage.add(r)
				dd.Sub += u.Total()
				a := getUse(agents, r.Subagent)
				a.usage.add(r)
				a.touch(r.Project)
			} else {
				dd.Main += u.Total()
			}
			if r.Skill != "" {
				s := getUse(skills, r.Skill)
				s.usage.add(r)
				s.touch(r.Project)
			}
			k := modelKey{r.Model, r.Effort}
			mr := models[k]
			if mr == nil {
				mr = &ModelRow{Model: r.Model, Effort: r.Effort}
				models[k] = mr
			}
			mr.Messages++
			mr.Usage.add(r)
		case ingest.KindTool:
			tools[r.Name]++
			switch r.Name {
			case "Skill":
				s := getUse(skills, r.Arg)
				s.calls++
				s.touch(r.Project)
			case "Agent", "Task":
				a := getUse(agents, r.Arg)
				a.calls++
				a.touch(r.Project)
			}
		case ingest.KindCommand:
			commands[r.Name]++
		case ingest.KindPrompt:
			rep.Prompts++
			p.row.Prompts++
		}
	}

	rep.Sessions = len(sessions)
	rep.Subagents = len(subagents)
	for _, tl := range timeline {
		slices.SortFunc(tl, func(a, b ingest.Record) int { return a.Time.Compare(b.Time) })
		for i := 1; i < len(tl); i++ {
			if gap := tl[i].Time.Sub(tl[i-1].Time); gap <= idleGap {
				rep.Active += gap
				projects[tl[i].Project].row.Active += gap
			}
		}
	}

	for _, p := range projects {
		p.row.Sessions = len(p.sessions)
		p.row.Subagents = len(p.subagents)
		rep.Projects = append(rep.Projects, p.row)
	}
	slices.SortFunc(rep.Projects, func(a, b ProjectRow) int {
		return cmp.Or(cmp.Compare(b.Usage.Total(), a.Usage.Total()), cmp.Compare(a.Name, b.Name))
	})
	rep.Skills = useRows(skills)
	rep.Agents = useRows(agents)
	rep.Commands = countRows(commands)
	rep.Tools = countRows(tools)
	for _, m := range models {
		rep.Models = append(rep.Models, *m)
	}
	slices.SortFunc(rep.Models, func(a, b ModelRow) int {
		return cmp.Or(cmp.Compare(b.Usage.Total(), a.Usage.Total()), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Effort, b.Effort))
	})
	rep.Days = dayRange(days, f.Since, now)
	for s, l := range live {
		l.Subagents = len(liveAgents[s])
		rep.Live = append(rep.Live, *l)
	}
	slices.SortFunc(rep.Live, func(a, b LiveRow) int { return b.Last.Compare(a.Last) })
	rep.AllProjects = slices.Sorted(maps.Keys(allProjects))
	return rep
}

func useRows(m map[string]*use) []UseRow {
	var rows []UseRow
	for name, u := range m {
		rows = append(rows, UseRow{Name: name, Calls: u.calls, Usage: u.usage, Projects: top(u.projects, 3)})
	}
	slices.SortFunc(rows, func(a, b UseRow) int {
		return cmp.Or(cmp.Compare(b.Usage.Total(), a.Usage.Total()), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Name, b.Name))
	})
	return rows
}

func countRows(m map[string]int) []CountRow {
	var rows []CountRow
	for name, n := range m {
		rows = append(rows, CountRow{name, n})
	}
	slices.SortFunc(rows, func(a, b CountRow) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name)) })
	return rows
}

func top(m map[string]int, n int) []string {
	keys := slices.Collect(maps.Keys(m))
	slices.SortFunc(keys, func(a, b string) int { return cmp.Or(cmp.Compare(m[b], m[a]), cmp.Compare(a, b)) })
	return keys[:min(n, len(keys))]
}

// dayRange fills the days between the first day with data (or since) and now.
func dayRange(days map[time.Time]*Day, since, now time.Time) []Day {
	if len(days) == 0 {
		return nil
	}
	first := slices.MinFunc(slices.Collect(maps.Keys(days)), time.Time.Compare)
	if !since.IsZero() {
		y, m, d := since.Local().Date()
		first = time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	}
	var out []Day
	for d := first; !d.After(now); d = d.AddDate(0, 0, 1) {
		if dd := days[d]; dd != nil {
			out = append(out, *dd)
		} else {
			out = append(out, Day{Date: d})
		}
	}
	return out
}
