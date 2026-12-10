package main

import (
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"ccstats/internal/ingest"
	"ccstats/internal/report"
)

//go:embed page.html
var pageFS embed.FS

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
}).ParseFS(pageFS, "page.html"))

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

func newHandler(store *ingest.Store) http.Handler {
	mux := http.NewServeMux()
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
		if err := page.Execute(w, d); err != nil {
			slog.Error("rendering page", "err", err)
		}
	})
	return mux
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
				b.Main = barPath(b.X, base-mh, b.W, mh, d.Sub == 0)
			}
			if d.Sub > 0 {
				b.Sub = barPath(b.X, base-mh-(plotH*float64(d.Sub)/float64(peak)), b.W, sh, true)
			}
		}
		c.Bars = append(c.Bars, b)
	}
	return c
}

// barPath draws a rect, rounding the top corners when round is set.
func barPath(x, y, w, h float64, round bool) string {
	r := 0.0
	if round {
		r = min(4, w/2, h)
	}
	return fmt.Sprintf("M%.1f %.1fv%.1fq0 %.1f %.1f %.1fh%.1fq%.1f 0 %.1f %.1fv%.1fz",
		x, y+h, -(h - r), -r, r, -r, w-2*r, r, r, r, h-r)
}
