# agent-hud

A local dashboard of Claude Code usage: tokens, active time, sessions and
subagent runs per project, and which skills, subagent types, slash commands,
tools, models and effort levels were used.

Each running session also has a live view at `/session/<id>`: an animated
graph of the main agent, its subagents and their tool calls, with a timeline
of the last minutes. Open it from "Running now" on the dashboard.

agent-hud tails the transcripts in `~/.claude/projects` every 10 seconds and
copies compact usage records into `~/.local/share/agent-hud/records.jsonl`.
Claude Code deletes old transcripts, so this store is the long-term history.

## Install

```sh
go build -o ~/.local/bin/agent-hud .
install -Dm644 agent-hud.service ~/.config/systemd/user/agent-hud.service
systemctl --user daemon-reload
systemctl --user enable --now agent-hud
```

Open <http://127.0.0.1:7878>. Logs: `journalctl --user -u agent-hud`.

The live view tails the session's transcript and subagent transcripts every
500 ms and streams the events over server-sent events. It needs no Claude Code
hooks or settings changes.

## Tour

[`tools/tour/tour.mp4`](tools/tour/tour.mp4) walks through the dashboard and
the live views in about a minute. `python3 tools/tour/tour.py` records it
again: it generates fake transcripts, runs agent-hud on them, and drives
headless Chrome through a script. It needs `go`, `google-chrome` and
`ffmpeg`; the video is stored with Git LFS.

## What the numbers mean

- **Tokens** are summed per API response. Input includes cache writes.
  Cache reads usually dominate the total; output is the column closest to
  work done.
- **Active time** sums the gaps between events on a session's main thread,
  skipping gaps over 5 minutes. Subagents run in parallel and add none.
- **Tokens under a skill** are the tokens Claude Code attributed to that
  skill while it was active, subagents included.
- **Projects** come from each message's working directory:
  `~/workspaces/<ws>/repos/<p>/…` maps to `<ws>/<p>`, other paths under
  `~/workspaces/<ws>` to `<ws>`, `~/projects/<p>/…` to `<p>`, and `~/tmp/…`
  to `tmp`.
