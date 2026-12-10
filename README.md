# agent-hud

A local dashboard for your Claude Code sessions: what ran, what it cost, and
what is running right now.

[![One-minute tour of agent-hud](tools/tour/tour.jpg)](tools/tour/tour.mp4)

**▶ [Watch the one-minute tour](tools/tour/tour.mp4)**

- **Dashboard**: tokens, active time and sessions per project, plus which
  skills, subagents, tools and models you used.
- **Live view**: every running session as a graph of the main agent, its
  subagents and their tool calls, with a timeline.

It reads the transcripts in `~/.claude/projects`. No hooks, no settings
changes.

## Install

```sh
go build -o ~/.local/bin/agent-hud .
install -Dm644 agent-hud.service ~/.config/systemd/user/agent-hud.service
systemctl --user daemon-reload
systemctl --user enable --now agent-hud
```

Open <http://127.0.0.1:7878>. Flags are in [USAGE.txt](USAGE.txt).

agent-hud keeps its own copy of the usage records in
`~/.local/share/agent-hud`, so your history survives Claude Code deleting old
transcripts.

## Reading the numbers

- **Tokens**: cache reads usually dominate. Output is the closest measure of
  work done.
- **Active time**: time on the main thread, skipping idle gaps over 5 minutes.
  Subagents add none.
