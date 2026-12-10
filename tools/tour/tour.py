"""Records a scripted tour of agent-hud as tour.mp4.

It generates fake transcripts, runs agent-hud on them, drives headless Chrome
through the features with real mouse input, and records the screen. Needs go,
google-chrome and ffmpeg; run it with: python3 tools/tour/tour.py"""
import base64, json, math, os, select, shutil, subprocess, sys, threading, time

import sim

HERE = os.path.dirname(os.path.abspath(__file__))
SRC = os.path.join(HERE, "src")
DATA = os.path.join(HERE, "data")
FRAMES = os.path.join(HERE, "frames")
BIN = os.path.join(HERE, "agent-hud")
REPO = os.path.dirname(os.path.dirname(HERE))
PORT = 7881
W, H = 1440, 900
BASE = f"http://127.0.0.1:{PORT}"


class CDP:
    """A Chrome DevTools Protocol client over --remote-debugging-pipe. A
    reader thread answers calls and saves screencast frames."""

    def __init__(self):
        r_chrome, self.w = os.pipe()
        self.r, w_chrome = os.pipe()
        self.proc = subprocess.Popen(
            ["google-chrome", "--headless=new", "--disable-gpu", "--no-first-run", "--hide-scrollbars",
             f"--user-data-dir={HERE}/chrome", "--remote-debugging-pipe", f"--window-size={W},{H}",
             "--force-device-scale-factor=1", "about:blank"],
            pass_fds=(3, 4), stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            preexec_fn=lambda: (os.dup2(r_chrome, 3), os.dup2(w_chrome, 4)))
        os.close(r_chrome)
        os.close(w_chrome)
        self.n = 0
        self.wait = {}
        self.lock = threading.Lock()
        self.sid = None
        self.loaded = threading.Event()
        self.frames = []
        self.recording = False
        threading.Thread(target=self.read, daemon=True).start()

    def send(self, method, params=None, sid=None):
        with self.lock:
            self.n += 1
            i = self.n
            m = {"id": i, "method": method, "params": params or {}}
            if sid:
                m["sessionId"] = sid
            ev = threading.Event()
            self.wait[i] = [ev, None]
            os.write(self.w, json.dumps(m).encode() + b"\0")
        return i, ev

    def call(self, method, params=None, page=True):
        i, ev = self.send(method, params, self.sid if page else None)
        if not ev.wait(15):
            raise RuntimeError(f"timeout: {method}")
        res = self.wait.pop(i)[1]
        if "error" in res:
            raise RuntimeError(f"{method}: {res['error']}")
        return res.get("result", {})

    def read(self):
        buf = b""
        while True:
            chunk = os.read(self.r, 1 << 22)
            if not chunk:
                return
            buf += chunk
            while b"\0" in buf:
                raw, buf = buf.split(b"\0", 1)
                m = json.loads(raw)
                if "id" in m and m["id"] in self.wait:
                    self.wait[m["id"]][1] = m
                    self.wait[m["id"]][0].set()
                    continue
                meth = m.get("method")
                if meth == "Page.screencastFrame":
                    p = m["params"]
                    if self.recording:
                        path = os.path.join(FRAMES, f"f{len(self.frames):05d}.jpg")
                        with open(path, "wb") as f:
                            f.write(base64.b64decode(p["data"]))
                        self.frames.append((p["metadata"]["timestamp"], path))
                    self.send("Page.screencastFrameAck", {"sessionId": p["sessionId"]}, self.sid)
                elif meth == "Page.loadEventFired":
                    self.loaded.set()
                elif meth == "Runtime.exceptionThrown":
                    print("EXCEPTION:", m["params"]["exceptionDetails"].get("exception", {}).get("description"), file=sys.stderr)


OVERLAY = r"""
(() => {
  const css = `
  #__cur{position:fixed;left:0;top:0;z-index:99999;pointer-events:none;transform:translate(-100px,-100px)}
  #__cur svg{filter:drop-shadow(0 2px 3px #000)}
  .__ring{position:fixed;width:36px;height:36px;margin:-18px 0 0 -18px;border:2px solid #ffb000;border-radius:50%;
    pointer-events:none;z-index:99998;animation:__ring .55s ease-out forwards}
  @keyframes __ring{from{transform:scale(.25);opacity:1}to{transform:scale(1.3);opacity:0}}
  #__cap{position:fixed;left:50%;top:78px;transform:translateX(-50%);z-index:99997;pointer-events:none;
    background:rgba(12,10,6,.94);border:1px solid #b8862b;color:#ffb000;font:600 20px/1.4 ui-monospace,Menlo,monospace;
    padding:.6rem 1.2rem;box-shadow:0 0 40px rgba(255,176,0,.18);white-space:nowrap;opacity:0;transition:opacity .35s}
  #__cap::before{content:"> ";color:#b8862b}
  #__cap.on{opacity:1}
  #__end{position:fixed;inset:0;z-index:99996;background:#0c0a06;display:flex;flex-direction:column;align-items:center;
    justify-content:center;gap:.6rem;color:#ffb000;font:18px ui-monospace,Menlo,monospace;opacity:0;transition:opacity .8s;pointer-events:none}
  #__end.on{opacity:1}
  #__end b{font-size:76px;text-shadow:0 0 22px rgba(255,176,0,.55)}
  #__end span{color:#b8862b}`;
  addEventListener('DOMContentLoaded', () => {
    const st = document.createElement('style'); st.textContent = css; document.head.append(st);
    const c = document.createElement('div'); c.id = '__cur';
    c.innerHTML = '<svg width="24" height="24" viewBox="0 0 24 24"><path d="M3 2 L3 19 L7.6 14.8 L10.8 21.6 L13.9 20.2 L10.8 13.6 L17 13.4 Z" fill="#fff6dc" stroke="#0c0a06" stroke-width="1.5" stroke-linejoin="round"/></svg>';
    document.body.append(c);
    const cap = document.createElement('div'); cap.id = '__cap'; document.body.append(cap);
    const end = document.createElement('div'); end.id = '__end'; document.body.append(end);
    addEventListener('mousemove', e => { c.style.transform = `translate(${e.clientX - 3}px,${e.clientY - 2}px)`; }, true);
    addEventListener('mousedown', e => {
      const r = document.createElement('div'); r.className = '__ring';
      r.style.left = e.clientX + 'px'; r.style.top = e.clientY + 'px';
      document.body.append(r); setTimeout(() => r.remove(), 700);
    }, true);
  });
  window.__caption = t => {
    const cap = document.getElementById('__cap');
    clearInterval(cap.__t);
    if (!t) { cap.classList.remove('on'); return; }
    cap.classList.add('on'); cap.textContent = '';
    let i = 0;
    cap.__t = setInterval(() => { cap.textContent = t.slice(0, ++i); if (i >= t.length) clearInterval(cap.__t); }, 16);
  };
  window.__end = (title, sub) => {
    const e = document.getElementById('__end');
    e.innerHTML = `<b>${title}</b><span>${sub}</span>`; e.classList.add('on');
  };
  // Director helpers for the live page; they read its globals when called.
  window.__q = {
    scene: p => [...scenes.values()].find(s => s.project === p),
    agent: (p, id) => window.__q.scene(p).agents.get(id),
    corner: (a, hx, hy) => { const r = rect(a); return toScreen(hx < 0 ? r.x : r.x + r.w, hy < 0 ? r.y : r.y + r.h); },
    inside: (a, fx, fy) => { const r = rect(a); return toScreen(r.x + r.w * fx, r.y + r.h * fy); },
    title: a => { const r = rect(a); return toScreen(r.x + r.w * 0.6, r.y); },
    wire: c => { const p = c.sc.agents.get(c.parent); const w = wire(p, c); return toScreen((w[2][0] + w[3][0]) / 2, w[3][1]); },
    ghost: a => { const g = a.ghostHit; return toScreen(g.x + g.w / 2, g.y + g.h / 2); },
    row: (a, i) => toScreen(rect(a).x + 150, a.rowsTop + (i + 0.5) * LINE),
    frameTitle: p => { const t = window.__q.scene(p).title; return toScreen(t.x + 30, t.y + t.h / 2); },
    el: sel => { const r = document.querySelector(sel).getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; },
    // fitScene returns the camera that frames one session, as fit() would.
    fitScene: (p, pad) => {
      const sc = window.__q.scene(p);
      const b = bounds(sc.agents.values(), true), t = titleRect(sc);
      const x0 = b.x0 - pad, y0 = Math.min(b.y0, t.y) - pad, x1 = b.x1 + pad, y1 = b.y1 + pad;
      const z = Math.min(1.15, view.w / (x1 - x0), (view.h - view.top - view.bottom) / (y1 - y0));
      return { x: (x0 + x1) / 2, y: (y0 + y1) / 2 - (view.top - view.bottom) / 2 / z, z };
    },
    tween: (x, y, z, ms) => {
      cam.auto = false;
      const s = { x: cam.x, y: cam.y, z: cam.z }, t0 = performance.now();
      const step = now => {
        const k = Math.min(1, (now - t0) / ms), e = k < .5 ? 4 * k * k * k : 1 - (-2 * k + 2) ** 3 / 2;
        cam.x = s.x + (x - s.x) * e; cam.y = s.y + (y - s.y) * e; cam.z = s.z + (z - s.z) * e;
        if (k < 1) requestAnimationFrame(step);
      };
      requestAnimationFrame(step);
    },
  };
})();
"""


class Director:
    def __init__(self, cdp, t0):
        self.c, self.t0 = cdp, t0
        self.x, self.y = W * 0.55, H * 0.45

    def until(self, t):
        late = time.time() - (self.t0 + t)
        if late > 0.3:
            print(f"step at {t}s started {late:.1f}s late", file=sys.stderr)
        time.sleep(max(0, -late))

    def js(self, expr):
        r = self.c.call("Runtime.evaluate", {"expression": expr, "returnByValue": True, "awaitPromise": True})
        if "exceptionDetails" in r:
            raise RuntimeError(f"{expr}: {r['exceptionDetails']}")
        return r["result"].get("value")

    def pt(self, expr):
        p = self.js(expr)
        return p["x"], p["y"]

    def mouse(self, typ, x, y, **kw):
        self.c.call("Input.dispatchMouseEvent", {"type": typ, "x": x, "y": y, **kw})

    def move(self, x, y, dur=0.55, buttons=0):
        x0, y0 = self.x, self.y
        dist = math.hypot(x - x0, y - y0) or 1
        # A slight arc reads as a hand, not a robot.
        bend = min(60, dist * 0.12)
        # Steps follow the clock, since each event costs a round trip.
        start = time.time()
        while True:
            k = min(1, (time.time() - start) / dur)
            e = k * k * (3 - 2 * k)
            arc = bend * math.sin(math.pi * k)
            self.mouse("mouseMoved", x0 + (x - x0) * e - (y - y0) / dist * arc, y0 + (y - y0) * e + (x - x0) / dist * arc,
                       button="left" if buttons else "none", buttons=buttons)
            if k >= 1:
                break
            time.sleep(1 / 60)
        self.x, self.y = x, y

    def click(self, x, y, dur=0.55):
        self.move(x, y, dur)
        time.sleep(0.12)
        self.mouse("mousePressed", x, y, button="left", buttons=1, clickCount=1)
        time.sleep(0.08)
        self.mouse("mouseReleased", x, y, button="left", buttons=0, clickCount=1)

    def drag(self, x0, y0, x1, y1, dur=1.0):
        self.move(x0, y0, 0.5)
        time.sleep(0.15)
        self.mouse("mousePressed", x0, y0, button="left", buttons=1, clickCount=1)
        self.move(x1, y1, dur, buttons=1)
        time.sleep(0.1)
        self.mouse("mouseReleased", x1, y1, button="left", buttons=0, clickCount=1)

    def wheel(self, x, y, dy, n, gap=0.3):
        self.move(x, y, 0.5)
        for _ in range(n):
            self.mouse("mouseWheel", x, y, deltaX=0, deltaY=dy)
            time.sleep(gap)

    def cap(self, text):
        self.js(f"__caption({json.dumps(text)})")

    def settle(self, timeout=4):
        """Waits until the camera stops moving, so screen points hold."""
        end = time.time() + timeout
        last = None
        while time.time() < end:
            now = self.js("[cam.x, cam.y, cam.z].map(v => Math.round(v * 100))")
            if now == last:
                return
            last = now
            time.sleep(0.15)

    def goto(self, url):
        self.c.loaded.clear()
        self.c.call("Page.navigate", {"url": url})
        self.c.loaded.wait(10)
        self.mouse("mouseMoved", self.x, self.y)


def tour(d):
    api = "skyline/api"
    # Dashboard.
    d.until(0.4)
    d.cap("agent-hud · every Claude Code session on this machine, in one place")
    d.move(W * 0.5, H * 0.32, 1.0)
    d.until(2.2)
    d.js("scrollTo({top: document.querySelectorAll('section')[2].offsetTop - 60, behavior: 'smooth'})")
    d.move(W * 0.62, H * 0.5, 1.2)
    d.until(4.0)
    d.cap("tokens, active time, skills and subagents · per project, per day")
    d.js("scrollTo({top: document.querySelectorAll('section')[3].offsetTop - 60, behavior: 'smooth'})")
    d.until(6.0)
    d.js("scrollTo({top: 0, behavior: 'smooth'})")
    d.until(7.0)
    d.click(*d.pt("__q.el('a[href=\"/live\"]')"), dur=0.8)
    d.goto(BASE + "/live")

    # Overview.
    d.until(8.6)
    d.cap("watch --all · every running session, live")
    d.move(W * 0.45, H * 0.45, 1.2)
    d.until(11.2)
    d.cap("tidy re-packs the view every 10 s · click to pause it")
    d.click(*d.pt("__q.el('#tidy')"), dur=1.0)
    d.until(14.5)
    d.cap("skyline/api is about to fan out into subagents…")
    d.move(*d.pt(f"__q.inside(__q.agent('{api}', 'main'), 0.5, 0.5)"), 1.0)

    # Spawn at 17; then frame the session.
    d.until(18.3)
    d.js(f"(() => {{ const f = __q.fitScene('{api}', 70); __q.tween(f.x, f.y, f.z, 1600); }})()")
    d.until(20.2)
    d.cap("tasks run down the wires · tool calls type in as they happen")
    d.move(*d.pt(f"__q.inside(__q.agent('{api}', 'a2tests'), 0.5, 0.45)"), 1.4)

    # Scroll a log.
    d.until(24.0)
    d.cap("scroll a box to read its whole tool log")
    x, y = d.pt(f"__q.inside(__q.agent('{api}', 'main'), 0.45, 0.5)")
    d.wheel(x, y, -100, 3, 0.35)
    time.sleep(0.6)
    d.wheel(x, y, 100, 3, 0.25)

    # Resize.
    d.until(27.6)
    d.cap("drag a corner to resize · neighbours stay put")
    x, y = d.pt(f"__q.corner(__q.agent('{api}', 'main'), -1, 1)")
    d.drag(x, y, x - 40, y + 120, 1.3)

    # Move.
    d.until(30.8)
    d.cap("drag a title bar to move a box")
    x, y = d.pt(f"__q.title(__q.agent('{api}', 'a3review'))")
    d.drag(x, y, x + 110, y + 40, 1.0)

    # Wire history: the message to a1bucket goes out at 33.
    d.until(33.6)
    d.cap("click a wire · everything passed between agent and subagent")
    d.click(*d.pt(f"__q.wire(__q.agent('{api}', 'a1bucket'))"), dur=0.9)
    d.until(36.6)
    d.click(*d.pt("__q.el('#card details summary')"), dur=0.7)
    d.until(39.2)
    d.click(*d.pt("__q.el('#card-body button')"), dur=0.7)

    # Ghost: a2tests hands back at 38.
    d.until(40.4)
    d.cap("finished subagents linger as ghosts · click twice to dismiss")
    d.click(*d.pt(f"__q.ghost(__q.agent('{api}', 'a2tests'))"), dur=0.9)
    time.sleep(0.55)
    d.click(d.x, d.y, dur=0.1)

    # Details.
    d.until(43.8)
    d.cap("click any box or row for the details")
    d.click(*d.pt(f"__q.row(__q.agent('{api}', 'a1bucket'), 1)"), dur=0.9)
    d.until(46.8)
    d.click(*d.pt("__q.el('#card-body button')"), dur=0.7)

    # Tidy.
    d.until(48.2)
    d.cap("tidy · re-pack and refit everything")
    d.js("tidyLeft = 2; renderTidy()")
    d.click(*d.pt("__q.el('#tidy')"), dur=0.9)
    d.until(52.0)
    d.settle()
    d.cap("the timeline · who did what, minute by minute")
    d.move(W * 0.7, H * 0.9, 1.2)

    # One session.
    d.until(55.5)
    d.cap("click a session's title to open it on its own")
    d.c.loaded.clear()
    d.click(*d.pt("__q.frameTitle('pixel-forge')"), dur=1.0)
    d.c.loaded.wait(10)
    d.until(57.5)
    d.cap("one session, full detail")
    d.move(W * 0.5, H * 0.45, 1.5)
    d.until(61.0)
    d.cap("")
    d.js("__end('agent-hud', 'reads Claude Code transcripts · no hooks · runs locally')")
    time.sleep(3.5)


def main():
    for p in (SRC, DATA, FRAMES):
        shutil.rmtree(p, ignore_errors=True)
        os.makedirs(p)
    subprocess.run(["go", "build", "-o", BIN, "."], cwd=REPO, check=True)
    sim.history(SRC)
    srv = subprocess.Popen([BIN, "serve", "-addr", f"127.0.0.1:{PORT}", "-source", SRC, "-data", DATA, "-interval", "1s"],
                           stdout=subprocess.DEVNULL, stderr=open(os.path.join(HERE, "server.log"), "w"))
    t0 = time.time() + 12
    sim.start_live(SRC, t0)
    c = CDP()
    try:
        tid = c.call("Target.createTarget", {"url": "about:blank"}, page=False)["targetId"]
        c.sid = c.call("Target.attachToTarget", {"targetId": tid, "flatten": True}, page=False)["sessionId"]
        for m in ("Page.enable", "Runtime.enable"):
            c.call(m)
        c.call("Emulation.setDeviceMetricsOverride", {"width": W, "height": H, "deviceScaleFactor": 1, "mobile": False})
        c.call("Page.addScriptToEvaluateOnNewDocument", {"source": OVERLAY})
        d = Director(c, t0)
        d.until(-2.5)
        d.goto(BASE + "/?range=30d")
        c.call("Page.startScreencast", {"format": "jpeg", "quality": 90, "maxWidth": W, "maxHeight": H, "everyNthFrame": 1})
        d.until(0)
        c.recording = True
        tour(d)
        c.recording = False
        c.call("Page.stopScreencast")
    finally:
        c.proc.terminate()
        srv.terminate()

    # Frames arrive when the page repaints, so each one lasts until the next.
    frames = c.frames
    with open(os.path.join(HERE, "frames.txt"), "w") as f:
        for (t, p), nxt in zip(frames, frames[1:] + [(frames[-1][0] + 1 / 30, None)]):
            f.write(f"file '{p}'\nduration {max(0.001, nxt[0] - t):.4f}\n")
        f.write(f"file '{frames[-1][1]}'\n")
    out = os.path.join(HERE, "tour.mp4")
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "concat", "-safe", "0", "-i", os.path.join(HERE, "frames.txt"),
                    "-vf", "fps=30,format=yuv420p", "-c:v", "libx264", "-preset", "slow", "-crf", "20",
                    "-movflags", "+faststart", out], check=True)
    print(f"{len(frames)} frames over {frames[-1][0] - frames[0][0]:.1f}s -> {out}")


if __name__ == "__main__":
    main()
