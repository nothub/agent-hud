"""Fake Claude Code transcripts for the tour: a month of history, and live
sessions that act on a schedule relative to the recording's start."""
import datetime, json, os, random, threading, time, uuid

HOME = "/home/hub"
_ids = 0
_ids_lock = threading.Lock()


def nid(prefix):
    global _ids
    with _ids_lock:
        _ids += 1
        return f"{prefix}_{_ids:06d}"


def iso(t):
    return datetime.datetime.fromtimestamp(t, datetime.timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def enc(cwd):
    return cwd.replace("/", "-")


class Writer:
    """Appends transcript lines for one session, stamped with a clock."""

    def __init__(self, root, cwd, sid=None, clock=time.time):
        self.cwd, self.sid, self.clock = cwd, sid or str(uuid.uuid4()), clock
        self.dir = os.path.join(root, enc(cwd))
        self.sub = os.path.join(self.dir, self.sid, "subagents")
        os.makedirs(self.sub, exist_ok=True)
        self.main = os.path.join(self.dir, self.sid + ".jsonl")
        self.locks = {}
        self.ctx = {}

    def path(self, agent):
        return self.main if agent is None else os.path.join(self.sub, f"agent-{agent}.jsonl")

    def line(self, agent, d):
        d.setdefault("timestamp", iso(self.clock()))
        d.update(sessionId=self.sid, cwd=self.cwd)
        p = self.path(agent)
        lock = self.locks.setdefault(p, threading.Lock())
        with lock, open(p, "a") as f:
            f.write(json.dumps(d, separators=(",", ":")) + "\n")

    def asst(self, agent, content, model="claude-opus-5-5", extra=None):
        c = self.ctx.get(agent, random.randint(18000, 40000)) + random.randint(600, 4000)
        self.ctx[agent] = c
        d = {"type": "assistant", "uuid": str(uuid.uuid4()), "effort": "high", "message": {
            "model": model, "id": nid("msg"), "content": content,
            "usage": {"input_tokens": random.randint(2, 30), "cache_creation_input_tokens": random.randint(300, 5000),
                      "cache_read_input_tokens": c, "output_tokens": random.randint(60, 1400)}}}
        if extra:
            d.update(extra)
        self.line(agent, d)

    def user(self, agent, content, **kw):
        self.line(agent, {"type": "user", "uuid": str(uuid.uuid4()), "message": {"role": "user", "content": content}, **kw})

    def tool_start(self, agent, name, inp, model="claude-opus-5-5", extra=None):
        tid = nid("toolu")
        self.asst(agent, [{"type": "tool_use", "id": tid, "name": name, "input": inp}], model, extra)
        return tid

    def tool_end(self, agent, tid, result="ok", err=False):
        self.user(agent, [{"type": "tool_result", "tool_use_id": tid, "is_error": err, "content": [{"type": "text", "text": result}]}])

    def meta(self, aid, **kw):
        p = os.path.join(self.sub, f"agent-{aid}.meta.json")
        m = json.load(open(p)) if os.path.exists(p) else {}
        m.update(kw)
        json.dump(m, open(p, "w"))


# ------------------------------------------------------------------ history

PROJECTS = [
    ("skyline/api", f"{HOME}/workspaces/skyline/repos/api", 5),
    ("skyline/web", f"{HOME}/workspaces/skyline/repos/web", 3),
    ("pixel-forge", f"{HOME}/projects/pixel-forge", 4),
    ("ledger", f"{HOME}/projects/ledger", 2),
    ("dotfiles", f"{HOME}/projects/dotfiles", 1),
    ("infra", f"{HOME}/projects/infra", 2),
]
SKILLS = ["test-driven-development", "go-development", "code-review-and-quality",
          "debugging-and-error-recovery", "frontend-ui-engineering", "documentation-and-adrs"]
AGENTS = [("general-purpose", 6), ("Explore", 3), ("code-reviewer", 2)]
TOOLS = [("Read", lambda: {"file_path": random.choice(["internal/http/server.go", "README.md", "go.mod", "web/app.ts", "Makefile"])}),
         ("Edit", lambda: {"file_path": random.choice(["internal/store/db.go", "web/view.ts", "cmd/main.go"])}),
         ("Bash", lambda: {"command": random.choice(["go test ./...", "npm run build", "git status"]), "description": "Run checks"}),
         ("Grep", lambda: {"pattern": random.choice(["TODO", "func New", "export"])}),
         ("Write", lambda: {"file_path": "internal/store/db_test.go"})]


def weighted(items):
    return random.choices([i[:-1] if len(i) > 2 else i[0] for i in items], weights=[i[-1] for i in items])[0]


def history(root, days=30, seed=7):
    """Writes days of finished sessions, busier and more subagent-heavy
    towards today."""
    random.seed(seed)
    now = time.time()
    for d in range(days, 0, -1):
        day = now - d * 86400
        weekend = datetime.datetime.fromtimestamp(day).weekday() >= 5
        growth = 1 + (days - d) / days
        for _ in range(random.randint(1, 3) if weekend else int(random.randint(2, 5) * growth)):
            name, cwd = weighted(PROJECTS)
            t = [day - day % 86400 + random.randint(8, 21) * 3600 + random.randint(0, 3000)]
            w = Writer(root, cwd, clock=lambda: t[0])
            skill = None
            for i in range(random.randint(25, int(90 * growth))):
                t[0] += random.randint(5, 50)
                if i % 15 == 0:
                    w.user(None, random.choice(["fix the failing test", "add pagination to the list endpoint",
                                                "review the last commit", "why is the build slow?"]))
                if random.random() < 0.04:
                    w.user(None, f"<command-message>x</command-message>\n<command-name>/{random.choice(['spec', 'implement', 'clear', 'review'])}</command-name>")
                if random.random() < 0.05:
                    skill = random.choice(SKILLS)
                    w.tool_start(None, "Skill", {"skill": skill})
                extra = {"attributionSkill": skill} if skill else None
                if random.random() < 0.45:
                    tool, inp = random.choice(TOOLS)
                    tid = w.tool_start(None, tool, inp(), extra=extra)
                    t[0] += random.randint(1, 8)
                    w.tool_end(None, tid)
                else:
                    w.asst(None, [{"type": "text", "text": "Done."}], extra=extra)
            if random.random() < 0.25 * growth:
                for _ in range(random.randint(1, int(3 * growth))):
                    typ = weighted(AGENTS)
                    aid = uuid.uuid4().hex[:17]
                    tid = w.tool_start(None, "Agent", {"description": "Investigate", "subagent_type": typ, "prompt": "Look into it."})
                    w.meta(aid, agentType=typ, description="Investigate", toolUseId=tid, finished=True)
                    model = random.choice(["claude-sonnet-5-5", "claude-haiku-5-5", "claude-opus-5-5"])
                    for _ in range(random.randint(10, int(50 * growth))):
                        t[0] += random.randint(3, 30)
                        tool, inp = random.choice(TOOLS)
                        tt = w.tool_start(aid, tool, inp(), model=model, extra={"attributionAgent": typ})
                        w.tool_end(aid, tt)
                    w.tool_end(None, tid, "Async agent launched successfully.")


# ------------------------------------------------------------------ live

class Live:
    """A live session whose agents work in background threads. All times
    are seconds relative to t0, the recording's start."""

    def __init__(self, root, cwd, t0):
        self.w = Writer(root, cwd)
        self.t0 = t0
        self.run = {}  # agent -> token of its current worker; None stops it

    def at(self, t):
        time.sleep(max(0, self.t0 + t - time.time()))

    def work(self, agent, tools, pace, model="claude-opus-5-5", msgs=(), long=None):
        """Calls tools in a loop until stopped. long is (every, tool) for an
        occasional slow call."""
        token = object()
        self.run[agent] = token
        n = 0
        while self.run.get(agent) is token:
            n += 1
            if long and n % long[0] == 0:
                name, inp, dur = long[1]
            else:
                name, inp = random.choice(tools)
                dur = random.uniform(0.4, 1.6)
            extra = {"attributionAgent": "general-purpose"} if agent else None
            tid = self.w.tool_start(agent, name, inp, model=model, extra=extra)
            time.sleep(dur)
            if self.run.get(agent) is not token:
                self.w.tool_end(agent, tid)
                break
            self.w.tool_end(agent, tid, err=random.random() < 0.06)
            if msgs and random.random() < 0.3:
                self.w.asst(agent, [{"type": "text", "text": random.choice(msgs)}], model=model)
            time.sleep(random.uniform(*pace))

    def bg(self, fn, *a, **kw):
        threading.Thread(target=fn, args=a, kwargs=kw, daemon=True).start()

    def spawn(self, aid, typ, desc, prompt, model="claude-sonnet-5-5"):
        tid = self.w.tool_start(None, "Agent", {"description": desc, "subagent_type": typ, "model": "sonnet", "prompt": prompt})
        self.w.tool_end(None, tid, f"Async agent launched successfully.\nagentId: {aid}")
        self.w.meta(aid, agentType=typ, description=desc, toolUseId=tid, requestShape="background", model="sonnet")
        self.w.user(aid, prompt)
        return tid

    def send(self, to, text):
        tid = self.w.tool_start(None, "SendMessage", {"to": to, "summary": text[:40], "message": text})
        self.w.tool_end(None, tid, '{"success":true}')

    def handback(self, aid, text, model="claude-sonnet-5-5"):
        self.run[aid] = None
        time.sleep(0.3)
        tid = self.w.tool_start(aid, "SubagentHandback", {"message": text}, model=model)
        self.w.tool_end(aid, tid, '{"success":true}')
        self.w.meta(aid, finished=True)


API_MAIN = [("Read", {"file_path": "internal/http/middleware.go"}), ("Grep", {"pattern": "RateLimit"}),
            ("Read", {"file_path": "internal/http/router.go"}), ("Bash", {"command": "go build ./...", "description": "Build the module"}),
            ("Edit", {"file_path": "internal/http/middleware.go"}), ("Read", {"file_path": "docs/api.md"})]
API_SUB = {
    "bucket": [("Write", {"file_path": "internal/ratelimit/bucket.go"}), ("Edit", {"file_path": "internal/ratelimit/bucket.go"}),
               ("Bash", {"command": "go vet ./internal/ratelimit/", "description": "Vet the package"}), ("Read", {"file_path": "internal/clock/clock.go"})],
    "tests": [("Write", {"file_path": "internal/ratelimit/bucket_test.go"}), ("Bash", {"command": "go test ./internal/ratelimit/", "description": "Run the tests"}),
              ("Edit", {"file_path": "internal/ratelimit/bucket_test.go"}), ("Read", {"file_path": "internal/ratelimit/bucket.go"})],
    "review": [("Read", {"file_path": "internal/http/middleware.go"}), ("Grep", {"pattern": "X-RateLimit"}),
               ("Bash", {"command": "git diff main", "description": "Read the diff"}), ("Read", {"file_path": "internal/ratelimit/bucket.go"})],
}

TASKS = {
    "bucket": "Implement a token bucket rate limiter in internal/ratelimit.\n\nRequirements:\n- one bucket per client key (API token, else remote IP)\n- refill rate and burst size come from config\n- safe for concurrent use; no global lock on the hot path\n- inject the clock so tests can control time\n\nExpose `Allow(key string) (ok bool, retryAfter time.Duration)`.\nDo not wire it into the router; another agent does that.",
    "tests": "Write table-driven tests for internal/ratelimit.\n\nCover:\n- a fresh key gets the full burst\n- tokens refill at the configured rate\n- independent keys do not share buckets\n- Retry-After is correct to the millisecond\n- 1000 goroutines hammering one key never over-admit\n\nUse the fake clock in internal/clock. Report any bug you find instead of fixing it.",
    "review": "Review the rate limiting change on this branch for correctness and API design.\n\nFocus on:\n- headers: X-RateLimit-Limit, -Remaining, -Reset and Retry-After on 429\n- behaviour behind the load balancer (X-Forwarded-For)\n- memory growth from abandoned keys\n\nReport findings ranked by severity. Do not edit files.",
}


def live_api(root, t0):
    s = Live(root, f"{HOME}/workspaces/skyline/repos/api", t0)
    s.at(-6)
    s.w.user(None, "Add per-client rate limiting to the public API and cover it with tests. Use subagents for the parts that can run in parallel.")
    s.bg(s.work, None, API_MAIN, (0.4, 1.0), msgs=["The router has one middleware chain; the limiter fits after auth.",
                                                   "Splitting this into limiter, tests and a review."])
    s.at(17)
    s.run[None] = None
    for aid, typ, desc, key in [("a1bucket", "general-purpose", "Implement the token bucket", "bucket"),
                                ("a2tests", "general-purpose", "Write rate limit tests", "tests"),
                                ("a3review", "code-reviewer", "Review the middleware", "review")]:
        s.spawn(aid, typ, desc, TASKS[key])
        long = (5, ("Bash", {"command": "go test -race ./internal/ratelimit/", "description": "Race test"}, 6.0)) if key == "tests" else None
        s.bg(s.work, aid, API_SUB[key], (0.3, 0.9), model="claude-sonnet-5-5", long=long,
             msgs=["Buckets live in a sync.Map keyed by client.", "Refill is computed lazily on each call.",
                   "Retry-After rounds up to the next whole second."])
        time.sleep(0.6)
    time.sleep(1.5)
    s.bg(s.work, None, API_MAIN[:3], (2.5, 4.0))
    s.at(33)
    s.send("a1bucket", "Also cap bursts at 20 requests per client, whatever the config says. The billing team asked for a hard ceiling.")
    s.at(38)
    s.handback("a2tests", "Tests written: 14 cases in internal/ratelimit/bucket_test.go, all passing with -race.\n\nOne real bug found and left for you:\n- Allow() reads the clock twice, so under contention a refill can be counted twice.\n  bucket.go:58, reproduced by TestConcurrentRefill (skipped, with a TODO).\n\nCoverage of the package: 94.1%.")
    s.at(55)
    s.handback("a3review", "Two findings:\n1. high: X-Forwarded-For is trusted from any peer; spoofable. Trust it only from the load balancer's range.\n2. medium: buckets for one-off clients are never evicted. Add a TTL sweep.")


WEB_MAIN = [("Read", {"file_path": "web/src/views/Usage.ts"}), ("Edit", {"file_path": "web/src/views/Usage.ts"}),
            ("Bash", {"command": "npm run test -- usage", "description": "Run view tests"}), ("Grep", {"pattern": "formatTokens"})]


def live_web(root, t0):
    s = Live(root, f"{HOME}/workspaces/skyline/repos/web", t0)
    s.at(-6)
    s.w.user(None, "The usage chart should show the 429s from the new rate limiter.")
    s.work(None, WEB_MAIN, (2.0, 4.5), msgs=["The chart reads /v1/usage; adding a rejected series."])


FORGE_MAIN = [("Read", {"file_path": "tools/pack.py"}), ("Bash", {"command": "python3 tools/pack.py --check", "description": "Check atlases"})]
FORGE_SUB = [("Bash", {"command": "python3 tools/pack.py sprites/units", "description": "Pack unit sprites"}),
             ("Read", {"file_path": "sprites/units/knight_walk.png"}), ("Write", {"file_path": "atlas/units.json"}),
             ("Bash", {"command": "python3 tools/lint_atlas.py atlas/units.json", "description": "Lint the atlas"})]


def live_forge(root, t0):
    s = Live(root, f"{HOME}/projects/pixel-forge", t0)
    s.at(-6)
    s.w.user(None, "Repack the unit sprites at 2x and regenerate the atlas metadata.")
    s.spawn("f1pack", "general-purpose", "Repack unit sprites at 2x", "Repack every sheet under sprites/units at 2x scale with nearest-neighbour filtering, then regenerate atlas/units.json and lint it.")
    s.bg(s.work, "f1pack", FORGE_SUB, (0.5, 1.2), model="claude-sonnet-5-5", msgs=["knight_walk has 8 frames; packing them in one row."])
    s.work(None, FORGE_MAIN, (4.0, 7.0))


def start_live(root, t0):
    for fn in (live_api, live_web, live_forge):
        threading.Thread(target=fn, args=(root, t0), daemon=True).start()
