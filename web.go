package main

import (
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"agent-hud/internal/ingest"
	"agent-hud/internal/live"
	"agent-hud/internal/report"
)

//go:embed page.html session.html
var pageFS embed.FS

//go:embed static
var staticFS embed.FS

var page = template.Must(template.New("page.html").Funcs(template.FuncMap{
	"tok": tok,
	"dur": dur,
	"ago": func(t time.Time) string {
		if d := time.Since(t); d >= time.Minute {
			return dur(d) + " ago"
		}
		return "just now"
	},
	"join":  strings.Join,
	"short": func(s string) string { return s[:min(8, len(s))] },
	"pct": func(part, whole int64) string {
		if whole == 0 {
			return "–"
		}
		return fmt.Sprintf("%.0f%%", 100*float64(part)/float64(whole))
	},
}).ParseFS(pageFS, "*.html"))

var ranges = []struct{ Key, Label string }{
	{"1d", "today"}, {"7d", "7 days"}, {"30d", "30 days"}, {"90d", "90 days"}, {"all", "all time"},
}

type pageData struct {
	report.Report
	Range, Project string
	Ranges         []struct{ Key, Label string }
	Chart          chart
	Now            time.Time
}

type sessionData struct {
	ID, Project string
	Stream      string // URL of the event stream the page follows
	Overview    bool   // the page shows every running session
	Live        []report.LiveRow
}

func newHandler(store *ingest.Store, source string) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		// Embedded files carry no modification time, so browsers guess how
		// long to cache them and keep stale scripts after an upgrade.
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})

	renderSession := func(w http.ResponseWriter, d sessionData) {
		d.Live = liveRows(store, time.Now())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := page.ExecuteTemplate(w, "session.html", d); err != nil {
			slog.Error("rendering session page", "err", err)
		}
	}

	mux.HandleFunc("GET /live", func(w http.ResponseWriter, r *http.Request) {
		renderSession(w, sessionData{Project: "all sessions", Stream: "/live/events", Overview: true})
	})

	mux.HandleFunc("GET /live/events", func(w http.ResponseWriter, r *http.Request) {
		streamSessions(w, r, source, func() []target {
			var ts []target
			for _, l := range liveRows(store, time.Now()) {
				ts = append(ts, target{l.Session, l.Project})
			}
			slices.SortFunc(ts, func(a, b target) int { return cmp.Or(cmp.Compare(a.project, b.project), cmp.Compare(a.id, b.id)) })
			return ts
		})
	})

	mux.HandleFunc("GET /session/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		renderSession(w, sessionData{ID: id, Project: projectOf(store.Records(), id), Stream: "/session/" + url.PathEscape(id) + "/events"})
	})

	mux.HandleFunc("GET /session/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		_, err := live.Open(source, id)
		if errors.Is(err, live.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.Error("opening session", "err", err)
			http.Error(w, "cannot open session", http.StatusInternalServerError)
			return
		}
		project := projectOf(store.Records(), id)
		streamSessions(w, r, source, func() []target { return []target{{id, project}} })
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		rng := r.URL.Query().Get("range")
		since, ok := sinceFor(rng, now)
		if !ok {
			rng = "7d"
			since, _ = sinceFor(rng, now)
		}
		project := r.URL.Query().Get("project")
		rep := report.Build(store.Records(), report.Filter{Since: since, Project: project}, now)
		d := pageData{Report: rep, Range: rng, Project: project, Ranges: ranges, Chart: newChart(rep.Days), Now: now}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := page.ExecuteTemplate(w, "page.html", d); err != nil {
			slog.Error("rendering page", "err", err)
		}
	})
	return mux
}

func liveRows(store *ingest.Store, now time.Time) []report.LiveRow {
	return report.Build(store.Records(), report.Filter{Since: now}, now).Live
}

// projectOf names the project of session id, or falls back to its short ID
// when the store has not seen the session yet.
func projectOf(recs []ingest.Record, id string) string {
	for _, r := range recs {
		if r.Session == id && r.AgentID == "" {
			return r.Project
		}
	}
	return "session " + id[:min(8, len(id))]
}

// target is a session a stream follows.
type target struct{ id, project string }

// liveMsg is one stream message about one session.
type liveMsg struct {
	Session string       `json:"session"`
	Project string       `json:"project,omitempty"`
	Events  []live.Event `json:"events"`
}

// streamSessions follows the sessions want returns, asking again every few
// seconds. A session's history goes out as one "replay" message when it is
// first seen, new events as "events" messages, and a "gone" message when
// want stops returning it.
func streamSessions(w http.ResponseWriter, r *http.Request, source string, want func() []target) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	send := func(name string, m liveMsg) error {
		if m.Events == nil {
			m.Events = []live.Event{}
		}
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b); err != nil {
			return err
		}
		return rc.Flush()
	}

	open := map[string]*live.Session{}
	follow := func() error {
		keep := map[string]bool{}
		for _, t := range want() {
			keep[t.id] = true
			if open[t.id] != nil {
				continue
			}
			s, err := live.Open(source, t.id)
			if err != nil {
				continue // not written yet, or pruned
			}
			evs, err := s.Poll()
			if err != nil {
				slog.Error("reading session", "session", t.id, "err", err)
				continue
			}
			open[t.id] = s
			if err := send("replay", liveMsg{Session: t.id, Project: t.project, Events: evs}); err != nil {
				return err
			}
		}
		for id := range open {
			if !keep[id] {
				delete(open, id)
				if err := send("gone", liveMsg{Session: id}); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if follow() != nil {
		return
	}
	poll := time.NewTicker(500 * time.Millisecond)
	defer poll.Stop()
	refollow := time.NewTicker(5 * time.Second)
	defer refollow.Stop()
	// Comments keep proxies and the browser from timing out a quiet stream.
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-refollow.C:
			if follow() != nil {
				return
			}
		case <-poll.C:
			for id, s := range open {
				evs, err := s.Poll()
				if err != nil {
					slog.Error("reading session", "session", id, "err", err)
					delete(open, id)
					if send("gone", liveMsg{Session: id}) != nil {
						return
					}
					continue
				}
				if len(evs) > 0 && send("events", liveMsg{Session: id, Events: evs}) != nil {
					return
				}
			}
		}
	}
}

// sinceFor returns the start of the range: whole local days, today included.
func sinceFor(rng string, now time.Time) (time.Time, bool) {
	days := map[string]int{"1d": 1, "7d": 7, "30d": 30, "90d": 90}
	if rng == "all" {
		return time.Time{}, true
	}
	n, ok := days[rng]
	if !ok {
		return time.Time{}, false
	}
	y, m, d := now.Date()
	return time.Date(y, m, d-n+1, 0, 0, 0, 0, now.Location()), true
}

func tok(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func dur(d time.Duration) string {
	d = d.Round(time.Minute)
	if h := int(d.Hours()); h > 0 {
		return fmt.Sprintf("%dh %02dm", h, int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

// chart is the daily token bar chart, laid out in SVG user units.
type chart struct {
	W, H, Top, Left, Bottom float64
	Bars                    []bar
	Ticks                   []tick
}

type bar struct {
	X, W, HitY, HitH float64
	Main, Sub        string // SVG path data, empty when zero
	Label, Title     string
}

type tick struct {
	Y     float64
	Label string
}

func newChart(days []report.Day) chart {
	c := chart{W: 800, H: 220, Top: 8, Left: 52, Bottom: 22}
	if len(days) == 0 {
		return c
	}
	var peak int64
	for _, d := range days {
		peak = max(peak, d.Main+d.Sub)
	}
	plotH := c.H - c.Top - c.Bottom
	base := c.H - c.Bottom
	for i := range 3 {
		v := peak * int64(i) / 2
		c.Ticks = append(c.Ticks, tick{Y: base - plotH*float64(i)/2, Label: tok(v)})
	}
	slot := (c.W - c.Left) / float64(len(days))
	gap := min(slot*0.25, 6)
	labelEvery := max(1, len(days)/10)
	for i, d := range days {
		b := bar{
			X:     c.Left + float64(i)*slot + gap/2,
			W:     slot - gap,
			HitY:  c.Top,
			HitH:  plotH,
			Title: fmt.Sprintf("%s: %s tokens (main %s, subagents %s)", d.Date.Format("Mon 2 Jan"), tok(d.Main+d.Sub), tok(d.Main), tok(d.Sub)),
		}
		if i%labelEvery == 0 {
			b.Label = d.Date.Format("2 Jan")
		}
		if peak > 0 {
			mh := plotH * float64(d.Main) / float64(peak)
			sh := plotH * float64(d.Sub) / float64(peak)
			if d.Sub > 0 && d.Main > 0 {
				sh = max(sh-2, 0.5) // 2px surface gap between the segments
			}
			if d.Main > 0 {
				b.Main = barPath(b.X, base-mh, b.W, mh)
			}
			if d.Sub > 0 {
				b.Sub = barPath(b.X, base-mh-(plotH*float64(d.Sub)/float64(peak)), b.W, sh)
			}
		}
		c.Bars = append(c.Bars, b)
	}
	return c
}

// barPath draws a square-cornered bar segment.
func barPath(x, y, w, h float64) string {
	return fmt.Sprintf("M%.1f %.1fh%.1fv%.1fh%.1fz", x, y, w, h, -w)
}
