# agent-hud

A local dashboard for your Claude Code sessions: what ran, what it cost, and
what is running right now.

![Tour of agent-hud](tools/tour/tour.gif)

- **Dashboard**: tokens, active time, skills, subagents and tools per project.
- **Live view**: each running session as a graph of its agents and tool calls.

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

History lives in `~/.local/share/agent-hud`, so it outlives old transcripts.

## Reading the numbers

- **Tokens**: cache reads usually dominate. Output is the closest measure of
  work done.
- **Active time**: time on the main thread, skipping idle gaps over 5 minutes.
  Subagents add none.
