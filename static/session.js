'use strict';

const C = {
  bg: '#0c0a06', ink: '#ffb000', dim: '#b8862b', rule: '#3a2d12',
  ok: '#33ff66', err: '#ff5f56', cyan: '#5fd7ff',
};
const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace';
const FONT_PX = 13, LINE = 18, PAD = 10;
const BOX_COLS = 69;
const TOOL_ROWS = { main: 10, sub: 8 };
const GAP_X = 96, GAP_Y = 22;
// In the overview each session is packed as a frame: FRAME_PAD around its
// boxes and title, SCENE_GAP between frames. Borders run midway between
// sessions, so boxes keep about FRAME_PAD + SCENE_GAP / 2 from them.
const FRAME_PAD = 28, SCENE_GAP = 200;
// Overview cells: the plane goes to whichever session's boxes are nearest,
// without limit, so only the borders between sessions exist. Borders are
// traced every CELL_FINE units within CELL_NEAR of the sessions, where they
// bend around boxes, and every CELL_COARSE units out to CELL_FAR, where they
// run nearly straight. CELL_FAR covers the view at the minimum zoom. Both
// reaches are multiples of CELL_COARSE so the two lattices line up.
const CELL_FINE = 16, CELL_COARSE = 64, CELL_NEAR = 1536, CELL_FAR = 8000;
// The borders are hidden for now; the gap between sessions alone separates them.
const SHOW_BORDERS = false;
// The overview title sits TITLE_RISE above the session's main box.
const TITLE_RISE = 30;
// A resized box stops RESIZE_GAP short of its neighbours, or WIRE_GAP short
// of a box it is wired to so the wire stays visible. CORNER_HIT is the grab
// radius of a corner in screen pixels.
const RESIZE_GAP = 14, WIRE_GAP = 48, CORNER_HIT = 12;
// Durations in ms. stale: a tool or subagent quiet this long was interrupted or killed.
// agent: how long a finished subagent stays on screen as a ghost.
const HOLD = { agent: 10 * 60e3, agentFade: 2000, active: 4000, msg: 8000, typing: 350, stale: 10 * 60e3 };
const PACKET_MS = 1100;
const TIMELINE_MAX_MS = 5 * 60e3, TIMELINE_MIN_MS = 60e3;
const SPINNER = '⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏';
// 8x8 pixel ghost that marks a finished subagent.
const GHOST = ['..####..', '.######.', '########', '#..##..#', '########', '########', '########', '#.#..#.#'];
// Clicking the ghost arms it: it turns into CROSS, and a second click within
// ARM_MS closes the box.
const CROSS = ['#......#', '.#....#.', '..#..#..', '...##...', '...##...', '..#..#..', '.#....#.', '#......#'];
const GHOST_PX = 2, ARM_MS = 1000;
// A box's scrollbar shows for SCROLL_SHOW ms after the last scroll, then
// fades over SCROLL_FADE ms.
const SCROLL_SHOW = 900, SCROLL_FADE = 400;

const overview = 'overview' in document.body.dataset;
const canvas = document.getElementById('graph');
const ctx = canvas.getContext('2d');
const timelineEl = document.getElementById('timeline');
const card = document.getElementById('card');
const cardBody = document.getElementById('card-body');
const statsEl = document.getElementById('stats');
const statusEl = document.getElementById('status');
const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)').matches;

ctx.font = `${FONT_PX}px ${MONO}`;
const CW = ctx.measureText('0').width;
const BOX_W = BOX_COLS * CW + 2 * PAD;

// A scene is one session: its agents, tool calls, packets and timeline lanes.
// Scenes keep the order they arrived in, which is the order they stack in.
const scenes = new Map();
let selected = null; // { sc, id } of the selected agent or tool call
const cam = { x: 0, y: 0, z: 1, auto: true };

function newScene(id, project) {
  return {
    id, project,
    agents: new Map(),
    tools: new Map(), // tool use id -> log entry, for tool_end and the detail card
    packets: [],
    lanes: new Map(), // agent id -> { name, blocks: [{ s, e, kind, error }] }
    // What agents handed each other: { wall, kind, from, to, toolId, text },
    // kind being task, message, report or result. A wire's history is
    // picked out of it when shown.
    xfers: [],
    first: 0, last: 0, // wall-clock times of the first and last event
    frame: null, title: null, // overview frame and its clickable title, in world units
  };
}

function* allAgents() {
  for (const sc of scenes.values()) yield* sc.agents.values();
}

// ---------------------------------------------------------------- events

// at converts an event's wall-clock time to the animation clock, so replayed
// events land in the past and their effects have already run.
function at(ev) {
  return performance.now() - Math.max(0, Date.now() - Date.parse(ev.t));
}

function lane(sc, id, name) {
  let l = sc.lanes.get(id);
  if (!l) { l = { name, blocks: [] }; sc.lanes.set(id, l); }
  return l;
}

function apply(sc, ev, live) {
  const t = at(ev);
  const wall = Date.parse(ev.t);
  sc.last = Math.max(sc.last, wall);
  sc.first = sc.first ? Math.min(sc.first, wall) : wall;
  const a = sc.agents.get(ev.agent);
  if (a) a.lastAt = Math.max(a.lastAt, t);
  if (ev.text) {
    const kind = ev.type === 'tool_end' ? 'result'
      : ev.name === 'SendMessage' ? 'message' : ev.name === 'SubagentHandback' ? 'report' : 'task';
    sc.xfers.push({ wall, kind, from: ev.agent, to: ev.to || '', toolId: ev.id, text: ev.text });
  }

  switch (ev.type) {
    case 'agent': {
      const parent = ev.agent === 'main' ? null : (sc.agents.has(ev.parent) ? ev.parent : 'main');
      const p = parent && sc.agents.get(parent);
      sc.agents.set(ev.agent, {
        sc, id: ev.agent, parent, name: ev.agent === 'main' ? 'main' : ev.name || 'agent', label: ev.label || '',
        toolUseId: ev.id || '', // the parent's Agent call that started it
        model: ev.model || '', x: p ? p.x : 0, y: p ? p.y : 0, tx: 0, ty: 0,
        born: t, bornWall: wall, lastAt: t, done: false, doneAt: 0,
        ctx: 0, out: 0, calls: 0, log: [], msg: null,
        ext: { l: 0, t: 0, r: 0, b: 0 }, // how far the user dragged each edge out
        scroll: 0, scrolledAt: -Infinity, // tool log rows scrolled back from the newest
      });
      // Subagent types repeat, so lanes are named by task. An event that came
      // first may have opened the lane without a name.
      const l = lane(sc, ev.agent, '');
      l.name ||= ev.agent === 'main' ? 'main' : ev.label || ev.name || 'agent';
      if (live) {
        if (parent) packet(sc, parent, ev.agent, C.ink);
        arrange();
      }
      break;
    }
    case 'agent_done':
      if (!a) break;
      a.done = true;
      a.doneAt = t;
      if (live && a.parent) packet(sc, a.id, a.parent, C.ok);
      break;
    case 'usage':
      if (!a) break;
      // The server omits zero counts.
      a.ctx = ev.context || 0;
      a.out += ev.output || 0;
      if (ev.model) a.model = ev.model;
      break;
    case 'thinking':
      lane(sc, ev.agent, '').blocks.push({ s: wall, e: wall, kind: 'think' });
      break;
    case 'message':
    case 'prompt':
      if (a) a.msg = { text: ev.label, at: t, user: ev.type === 'prompt' };
      lane(sc, ev.agent, '').blocks.push({ s: wall, e: wall, kind: ev.type });
      break;
    case 'tool_start': {
      lane(sc, ev.agent, '').blocks.push({ s: wall, e: 0, id: ev.id, kind: 'tool' });
      if (!a) break;
      const entry = { id: ev.id, agent: ev.agent, name: ev.name, label: ev.label || '', start: t, end: 0, error: false };
      a.calls++;
      a.log.push(entry);
      // While scrolled back, keep the same rows in view.
      if (a.scroll > 0) a.scroll++;
      if (a.log.length > 200) { a.log.shift(); a.scroll = Math.max(0, a.scroll - 1); }
      sc.tools.set(ev.id, entry);
      break;
    }
    case 'tool_end': {
      const l = sc.lanes.get(ev.agent);
      const b = l && l.blocks.findLast(b => b.id === ev.id);
      if (b) { b.e = wall; b.error = ev.error; }
      const entry = sc.tools.get(ev.id);
      if (entry) { entry.end = t; entry.error = ev.error; }
      break;
    }
  }
}

function packet(sc, from, to, color) {
  if (!reduceMotion) sc.packets.push({ from, to, color, t0: performance.now() });
}

// ---------------------------------------------------------------- layout

function children(sc, id) {
  return [...sc.agents.values()].filter(a => a.parent === id).sort((a, b) => a.born - b.born);
}

function boxH(a) {
  const rows = (a.id === 'main' ? 0 : 1) + 1 + (a.id === 'main' ? TOOL_ROWS.main : TOOL_ROWS.sub) + 1;
  return rows * LINE + 2 * PAD + 4;
}

// layoutScene draws a session's agents as a tree growing to the right from
// top: each agent sits vertically centred on the stack of its subagents.
// Boxes take their real size, resizes included. Positions are top-left of
// the unresized box, as rect expects.
function layoutScene(sc, top) {
  const main = sc.agents.get('main');
  const h = a => boxH(a) + a.ext.t + a.ext.b;
  const w = a => BOX_W + a.ext.l + a.ext.r;
  const spans = new Map();
  const span = a => {
    const kids = children(sc, a.id);
    const k = kids.reduce((s, c) => s + span(c), 0) + GAP_Y * Math.max(0, kids.length - 1);
    const s = Math.max(h(a), k);
    spans.set(a.id, s);
    return s;
  };
  const place = (a, x, y0) => {
    const s = spans.get(a.id);
    a.tx = x + a.ext.l;
    a.ty = y0 + s / 2 - h(a) / 2 + a.ext.t;
    const kids = children(sc, a.id);
    const k = kids.reduce((sum, c) => sum + spans.get(c.id), 0) + GAP_Y * Math.max(0, kids.length - 1);
    let y = y0 + (s - k) / 2;
    for (const c of kids) {
      place(c, x + w(a) + GAP_X, y);
      y += spans.get(c.id) + GAP_Y;
    }
  };
  span(main);
  place(main, 0, top);
}

// arrange gives every new box a position and leaves placed boxes where they
// are, so adding or closing a box never moves the others. A new box goes
// where a fresh layout would put it relative to its parent, or, for a new
// session, where the row packing would put the session; then it moves down
// past any box in its way. tidy() clears all positions for a fresh layout.
function arrange() {
  cellsDirty = true;
  const list = [...scenes.values()].filter(sc => sc.agents.has('main'));
  const kept = new Map();
  for (const a of allAgents()) if (a.placed) kept.set(a, [a.tx, a.ty]);

  // The fresh layout: each scene's tree, frames packed into rows with the
  // column count that fits the view at the largest zoom.
  for (const sc of list) {
    layoutScene(sc, 0);
    sc.frame = frameOf(sc);
  }
  const availW = Math.max(1, view.w), availH = Math.max(1, view.h - view.top - view.bottom);
  let best = null;
  for (let k = 1; k <= list.length; k++) {
    const p = shelf(list, k);
    const z = Math.min(availW / p.w, availH / p.h);
    if (!best || z > best.z) best = { z, p };
  }
  const ideal = new Map();
  list.forEach((sc, i) => {
    const [x, y] = best.p.at[i];
    const dx = x - sc.frame.x, dy = y - sc.frame.y;
    for (const a of sc.agents.values()) ideal.set(a, [a.tx + dx, a.ty + dy]);
  });

  for (const [a, [x, y]] of kept) { a.tx = x; a.ty = y; }
  const placed = [...kept.keys()];
  for (const sc of list) {
    // Parents first, so a new child can follow its parent's real position.
    const order = [sc.agents.get('main')];
    for (let i = 0; i < order.length; i++) order.push(...children(sc, order[i].id));
    const main = order[0];
    if (!main.placed) {
      placeScene(sc, order, ideal, placed);
      continue;
    }
    for (const a of order) {
      if (a.placed) continue;
      const [ix, iy] = ideal.get(a);
      const p = a.parent && sc.agents.get(a.parent);
      if (p) {
        const [px, py] = ideal.get(p);
        a.tx = p.tx + ix - px;
        a.ty = p.ty + iy - py;
      } else {
        a.tx = ix;
        a.ty = iy;
      }
      clearOf(a, placed);
      a.placed = true;
      placed.push(a);
    }
    sc.frame = frameOf(sc);
  }
}

// placeScene puts a session that has just arrived at its packed position as
// one block, then moves the whole block down until it keeps SCENE_GAP from
// every other session, so its boxes stay together.
function placeScene(sc, order, ideal, placed) {
  for (const a of order) [a.tx, a.ty] = ideal.get(a);
  const others = placed.filter(b => b.sc !== sc);
  for (let n = 0; n < 200; n++) {
    const b = bounds(order, true), t = titleRect(sc);
    const r = { x: b.x0, y: Math.min(b.y0, t.y), w: b.x1 - b.x0, h: b.y1 - Math.min(b.y0, t.y) };
    const hit = others.find(o => overlaps(r, rect(o, o.tx, o.ty), SCENE_GAP));
    if (!hit) break;
    const q = rect(hit, hit.tx, hit.ty);
    const dy = q.y + q.h + SCENE_GAP - r.y;
    for (const a of order) a.ty += dy;
  }
  for (const a of order) { a.placed = true; placed.push(a); }
  sc.frame = frameOf(sc);
}

// clearOf moves a down until it keeps its distance from every placed box:
// GAP_Y within its own session, SCENE_GAP to other sessions.
function clearOf(a, placed) {
  for (let n = 0; n < 200; n++) {
    const r = rect(a, a.tx, a.ty);
    const hit = placed.find(b => overlaps(r, rect(b, b.tx, b.ty), b.sc === a.sc ? GAP_Y : SCENE_GAP));
    if (!hit) return;
    const q = rect(hit, hit.tx, hit.ty);
    a.ty = q.y + q.h + (hit.sc === a.sc ? GAP_Y : SCENE_GAP) + a.ext.t;
  }
}

// frameOf returns a session's frame: its boxes and title at their layout
// positions, plus FRAME_PAD.
function frameOf(sc) {
  const b = bounds(sc.agents.values(), true);
  const t = titleRect(sc);
  const y0 = Math.min(b.y0, t.y);
  return { x: b.x0 - FRAME_PAD, y: y0 - FRAME_PAD, w: b.x1 - b.x0 + 2 * FRAME_PAD, h: b.y1 - y0 + 2 * FRAME_PAD };
}

// tidy forgets every box position, lays everything out afresh, and fits the
// camera to it.
function tidy() {
  for (const a of allAgents()) a.placed = false;
  arrange();
  cam.auto = true;
}

// shelf places scene frames left to right, k per row, each row as tall as
// its tallest frame. It returns each frame's top-left and the total size.
function shelf(list, k) {
  const at = [];
  let y = 0, w = 0;
  for (let i = 0; i < list.length; i += k) {
    const row = list.slice(i, i + k);
    let x = 0;
    for (const sc of row) { at.push([x, y]); x += sc.frame.w + SCENE_GAP; }
    w = Math.max(w, x - SCENE_GAP);
    y += Math.max(...row.map(sc => sc.frame.h)) + SCENE_GAP;
  }
  return { at, w, h: y - SCENE_GAP };
}

// bounds returns the box spanning the agents' rects, at their layout
// positions when targets is set.
function bounds(agents, targets) {
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  for (const a of agents) {
    const r = targets ? rect(a, a.tx, a.ty) : rect(a);
    x0 = Math.min(x0, r.x); x1 = Math.max(x1, r.x + r.w);
    y0 = Math.min(y0, r.y); y1 = Math.max(y1, r.y + r.h);
  }
  return x0 === Infinity ? null : { x0, y0, x1, y1 };
}

function overlaps(r, q, gap) {
  return r.x < q.x + q.w + gap && q.x < r.x + r.w + gap && r.y < q.y + q.h + gap && q.y < r.y + r.h + gap;
}

// rect is an agent's box: its layout size plus whatever the user dragged
// out. ox, oy default to the animated position.
function rect(a, ox = a.x, oy = a.y) {
  const e = a.ext;
  return { x: ox - e.l, y: oy - e.t, w: BOX_W + e.l + e.r, h: boxH(a) + e.t + e.b };
}

// wire returns the right-angled path from a parent box to a child box. It
// turns down close to the parent, in the gap the layout leaves before the
// child column, so a child dragged further out does not pull the vertical
// run under its siblings' boxes.
function wire(p, c) {
  const rp = rect(p), rc = rect(c);
  const y0 = rp.y + PAD + 2, y1 = rc.y + PAD + 2;
  const x0 = rp.x + rp.w, x1 = rc.x;
  const mx = x0 + Math.min(GAP_X / 2, Math.max(12, (x1 - x0) / 2));
  return [[x0, y0], [mx, y0], [mx, y1], [x1, y1]];
}

function pointOn(path, d) {
  for (let i = 1; i < path.length; i++) {
    const [ax, ay] = path[i - 1], [bx, by] = path[i];
    const len = Math.abs(bx - ax) + Math.abs(by - ay);
    if (d <= len) {
      const f = len ? d / len : 0;
      return [ax + (bx - ax) * f, ay + (by - ay) * f];
    }
    d -= len;
  }
  return path[path.length - 1];
}

function pathLen(path) {
  let n = 0;
  for (let i = 1; i < path.length; i++) n += Math.abs(path[i][0] - path[i - 1][0]) + Math.abs(path[i][1] - path[i - 1][1]);
  return n;
}

// ---------------------------------------------------------------- update

function update(now, dt) {
  const ease = Math.min(1, dt / 200);
  let relayout = false;
  for (const sc of scenes.values()) {
    for (const a of sc.agents.values()) {
      a.x += (a.tx - a.x) * ease;
      a.y += (a.ty - a.y) * ease;
    }
    if (prune(sc, now)) relayout = true;
    for (const t of sc.tools.values()) {
      if (!t.end && now - t.start > HOLD.stale) { t.end = now; t.stale = true; }
    }
    sc.packets = sc.packets.filter(p => now - p.t0 < PACKET_MS && sc.agents.has(p.from) && sc.agents.has(p.to));
  }
  if (relayout) arrange();
  if (cam.auto) fit(ease);
}

// prune ends subagents that went quiet, drops finished ones whose ghost time
// is up, and reattaches their orphans to main. It returns whether boxes went
// away. A replay runs it before its first layout, so subagents long gone
// never take part.
function prune(sc, now) {
  let removed = false;
  for (const a of sc.agents.values()) {
    if (!a.done && a.id !== 'main' && now - a.lastAt > HOLD.stale) { a.done = true; a.doneAt = a.lastAt + HOLD.stale; }
    if (a.done && now - a.doneAt > HOLD.agent + HOLD.agentFade) { removeAgent(a); removed = true; }
  }
  for (const a of sc.agents.values()) {
    if (a.parent && !sc.agents.has(a.parent)) { a.parent = 'main'; removed = true; }
  }
  return removed;
}

// removeAgent drops a finished subagent's box; the caller re-arranges.
function removeAgent(a) {
  const sc = a.sc;
  sc.agents.delete(a.id);
  for (const [tid, t] of sc.tools) if (t.agent === a.id) sc.tools.delete(tid);
  if (selected && selected.sc === sc && selected.id === a.id) closeCard();
}

function fit(ease) {
  let b = bounds(allAgents(), true);
  if (!b) return;
  if (overview) {
    for (const sc of scenes.values()) {
      if (!sc.frame) continue;
      b = { x0: Math.min(b.x0, sc.frame.x), y0: Math.min(b.y0, sc.frame.y), x1: Math.max(b.x1, sc.frame.x + sc.frame.w), y1: Math.max(b.y1, sc.frame.y + sc.frame.h) };
    }
  }
  const pad = 40;
  const x0 = b.x0 - pad, y0 = b.y0 - pad, x1 = b.x1 + pad, y1 = b.y1 + pad;
  const z = Math.min(1.2, view.w / (x1 - x0), (view.h - view.top - view.bottom) / (y1 - y0));
  const cx = (x0 + x1) / 2;
  // Centre the graph between the top bar and the timeline.
  const cy = (y0 + y1) / 2 - (view.top - view.bottom) / 2 / z;
  cam.x += (cx - cam.x) * ease;
  cam.y += (cy - cam.y) * ease;
  cam.z += (z - cam.z) * ease;
}

// view is the canvas area between the top bar and the timeline, measured on
// resize so frames do not force a layout.
const view = { w: 0, h: 0, top: 0, bottom: 0 };

// ---------------------------------------------------------------- drawing

function toScreen(x, y) {
  return { x: (x - cam.x) * cam.z + canvas.clientWidth / 2, y: (y - cam.y) * cam.z + canvas.clientHeight / 2 };
}
function toWorld(sx, sy) {
  return { x: (sx - canvas.clientWidth / 2) / cam.z + cam.x, y: (sy - canvas.clientHeight / 2) / cam.z + cam.y };
}

function drawBackground() {
  const w = canvas.clientWidth, h = canvas.clientHeight;
  ctx.fillStyle = C.bg;
  ctx.fillRect(0, 0, w, h);
  // Registration marks every 120 world units keep panning readable.
  const step = 120 * cam.z;
  if (step < 24) return;
  const o = toScreen(0, 0);
  ctx.strokeStyle = C.rule;
  ctx.lineWidth = 1;
  ctx.beginPath();
  for (let x = o.x % step; x < w; x += step) {
    for (let y = o.y % step; y < h; y += step) {
      ctx.moveTo(x - 3, y); ctx.lineTo(x + 3, y);
      ctx.moveTo(x, y - 3); ctx.lineTo(x, y + 3);
    }
  }
  ctx.stroke();
}

// drawOverlay darkens the edges like a CRT; the page's scanlines cover the canvas.
function drawOverlay() {
  const w = canvas.clientWidth, h = canvas.clientHeight;
  const v = ctx.createRadialGradient(w / 2, h / 2, Math.min(w, h) * 0.35, w / 2, h / 2, Math.max(w, h) * 0.75);
  v.addColorStop(0, 'rgba(0, 0, 0, 0)');
  v.addColorStop(1, 'rgba(0, 0, 0, 0.55)');
  ctx.fillStyle = v;
  ctx.fillRect(0, 0, w, h);
}

// cells holds the traced overview borders as [x1, y1, x2, y2] segments.
let cells = [], cellsDirty = true, cellsAt = 0;

// computeCells traces the borders between the overview's sessions: once
// finely near them, then coarsely further out, skipping what the fine pass
// covered.
function computeCells() {
  cellsDirty = false;
  cellsAt = performance.now();
  cells = [];
  const list = [...scenes.values()].filter(sc => sc.frame);
  if (!overview || list.length < 2) return;
  const shapes = list.map(sc => [...sc.agents.values()].map(a => rect(a, a.tx, a.ty)).concat([titleRect(sc)]));
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  for (const rs of shapes) for (const r of rs) {
    x0 = Math.min(x0, r.x); y0 = Math.min(y0, r.y); x1 = Math.max(x1, r.x + r.w); y1 = Math.max(y1, r.y + r.h);
  }
  const far = { x0: x0 - CELL_FAR, y0: y0 - CELL_FAR, x1: x1 + CELL_FAR, y1: y1 + CELL_FAR };
  const snap = (v, o) => o + Math.ceil((v - o) / CELL_COARSE) * CELL_COARSE;
  const near = {
    x0: x0 - CELL_NEAR, y0: y0 - CELL_NEAR,
    x1: snap(x1 + CELL_NEAR, far.x0), y1: snap(y1 + CELL_NEAR, far.y0),
  };
  trace(shapes, near, CELL_FINE, null);
  trace(shapes, far, CELL_COARSE, near);
}

// trace adds the borders inside box b, sampled every g units, skipping
// lattice squares that lie inside skip. Each sample measures its distance to
// every session's boxes and title, and the nearest session owns it.
// Marching squares on the difference of two sessions' distances then puts a
// border where they are equal, so borders curve around boxes.
function trace(shapes, b, g, skip) {
  const L = shapes.length;
  const nx = Math.round((b.x1 - b.x0) / g) + 1, ny = Math.round((b.y1 - b.y0) / g) + 1;
  const dist = new Float32Array(nx * ny * L);
  const owner = new Int16Array(nx * ny);
  for (let j = 0; j < ny; j++) {
    const py = b.y0 + j * g;
    for (let i = 0; i < nx; i++) {
      const px = b.x0 + i * g, k = j * nx + i;
      let best = 0;
      for (let s = 0; s < L; s++) {
        let d = Infinity;
        for (const r of shapes[s]) {
          const dx = Math.max(r.x - px, 0, px - r.x - r.w), dy = Math.max(r.y - py, 0, py - r.y - r.h);
          d = Math.min(d, Math.hypot(dx, dy));
        }
        dist[k * L + s] = d;
        if (d < dist[k * L + best]) best = s;
      }
      owner[k] = best;
    }
  }
  const D = (k, l) => dist[k * L + l];
  // cross returns where the border between the owners of samples a and b
  // crosses the segment between them.
  const cross = (ka, kb, ax, ay, bx, by) => {
    const la = owner[ka], lb = owner[kb];
    const fa = D(ka, la) - D(ka, lb), fb = D(kb, la) - D(kb, lb);
    const t = fa === fb ? 0.5 : Math.min(1, Math.max(0, fa / (fa - fb)));
    return [ax + (bx - ax) * t, ay + (by - ay) * t];
  };
  for (let j = 0; j < ny - 1; j++) {
    for (let i = 0; i < nx - 1; i++) {
      const xa = b.x0 + i * g, ya = b.y0 + j * g, xb = xa + g, yb = ya + g;
      if (skip && xa >= skip.x0 && xb <= skip.x1 && ya >= skip.y0 && yb <= skip.y1) continue;
      const k00 = j * nx + i, k10 = k00 + 1, k01 = k00 + nx, k11 = k01 + 1;
      const o = owner[k00];
      if (owner[k10] === o && owner[k01] === o && owner[k11] === o) continue;
      const pts = [];
      if (owner[k00] !== owner[k10]) pts.push(cross(k00, k10, xa, ya, xb, ya));
      if (owner[k10] !== owner[k11]) pts.push(cross(k10, k11, xb, ya, xb, yb));
      if (owner[k11] !== owner[k01]) pts.push(cross(k11, k01, xb, yb, xa, yb));
      if (owner[k01] !== owner[k00]) pts.push(cross(k01, k00, xa, yb, xa, ya));
      if (pts.length === 2) {
        cells.push([...pts[0], ...pts[1]]);
      } else {
        // Three owners meet, or a saddle: join each crossing to the middle.
        const cx = pts.reduce((s, p) => s + p[0], 0) / pts.length, cy = pts.reduce((s, p) => s + p[1], 0) / pts.length;
        for (const p of pts) cells.push([...p, cx, cy]);
      }
    }
  }
}

function drawCells() {
  ctx.lineCap = 'round';
  ctx.strokeStyle = C.ink;
  ctx.globalAlpha = 0.55;
  // Constant on screen, so the borders stay visible when zoomed far out.
  ctx.lineWidth = 1.5 / cam.z;
  ctx.beginPath();
  for (const [ax, ay, bx, by] of cells) {
    ctx.moveTo(ax, ay);
    ctx.lineTo(bx, by);
  }
  ctx.stroke();
  ctx.globalAlpha = 1;
  ctx.lineCap = 'butt';
}

// titleRect is where a session's overview title goes, at layout positions:
// just above its main box, as wide as it was last drawn.
function titleRect(sc) {
  const r = rect(sc.agents.get('main'), sc.agents.get('main').tx, sc.agents.get('main').ty);
  return { x: r.x, y: r.y - TITLE_RISE - LINE / 2, w: sc.titleW || 300, h: LINE };
}

// drawFrame labels one session in the overview with its project, short ID
// and liveness.
function drawFrame(sc) {
  const f = sc.frame;
  if (!f) return;
  const live = Date.now() - sc.last < 60e3;
  ctx.font = `bold ${FONT_PX + 2}px ${MONO}`;
  const title = ` ${sc.project} ${sc.id.slice(0, 8)} `;
  const state = live ? ' LIVE ' : ` idle ${elapsed(sc.last)} `;
  const tw = ctx.measureText(title).width;
  ctx.font = `${FONT_PX}px ${MONO}`;
  const sw = ctx.measureText(state).width;
  const r = rect(sc.agents.get('main'));
  const x = r.x + 4, y = r.y - TITLE_RISE;
  if (sc.titleW !== tw + sw + 16) { sc.titleW = tw + sw + 16; cellsDirty = true; }
  ctx.fillStyle = C.bg;
  ctx.fillRect(x - 4, y - LINE / 2 - 2, tw + sw + 16, LINE + 4);
  ctx.font = `bold ${FONT_PX + 2}px ${MONO}`;
  text(title, x, y + 5, C.ink, true);
  ctx.font = `${FONT_PX}px ${MONO}`;
  if (live) { ctx.fillStyle = C.ink; ctx.fillRect(x + tw + 6, y - LINE / 2 + 1, sw, LINE - 2); }
  text(state, x + tw + 6, y + 4, live ? C.bg : C.dim, false);
  sc.title = { x: x - 4, y: y - LINE / 2 - 2, w: tw + sw + 16, h: LINE + 4 };
}

function alphaOf(a, now) {
  if (!a.done) return Math.min(1, (now - a.born) / 300);
  const f = now - a.doneAt - HOLD.agent;
  return f <= 0 ? 1 : Math.max(0, 1 - f / HOLD.agentFade);
}

function isActive(a, now) {
  return !a.done && (now - a.lastAt < HOLD.active || a.log.some(t => !t.end));
}

function isSelected(sc, id) {
  return selected !== null && !selected.wire && selected.sc === sc && selected.id === id;
}

// A selected wire is named by its child agent.
function isWireSelected(c) {
  return selected !== null && selected.wire && selected.sc === c.sc && selected.id === c.id;
}

// xfersOf returns what passed along the wire from parent p to child c, oldest
// first, each marked down (to the child) or up.
function xfersOf(p, c) {
  const out = [];
  for (const x of c.sc.xfers) {
    let down;
    if (x.kind === 'task') { if (x.toolId !== c.toolUseId) continue; down = true; }
    else if (x.kind === 'result') { if (x.toolId !== c.toolUseId) continue; down = false; }
    else if (x.kind === 'report') { if (x.from !== c.id) continue; down = false; }
    else if (x.from === p.id && x.to === c.id) down = true;
    else if (x.from === c.id && x.to === p.id) down = false;
    else continue;
    out.push({ ...x, down });
  }
  return out.sort((a, b) => a.wall - b.wall);
}

function drawWires(sc, now) {
  ctx.lineWidth = 1.5;
  for (const c of sc.agents.values()) {
    const p = c.parent && sc.agents.get(c.parent);
    if (!p) continue;
    const path = wire(p, c);
    const sel = isWireSelected(c);
    ctx.globalAlpha = alphaOf(c, now);
    ctx.strokeStyle = sel ? C.ink : !c.done && isActive(c, now) ? C.dim : C.rule;
    ctx.lineWidth = sel ? 3 : 1.5;
    ctx.setLineDash(c.done && !sel ? [4, 4] : []);
    ctx.beginPath();
    path.forEach(([x, y], i) => (i ? ctx.lineTo(x, y) : ctx.moveTo(x, y)));
    ctx.stroke();
    ctx.setLineDash([]);
    // Arrowhead into the child.
    const [x, y] = path[path.length - 1];
    ctx.fillStyle = ctx.strokeStyle;
    ctx.beginPath();
    ctx.moveTo(x, y); ctx.lineTo(x - 8, y - 5); ctx.lineTo(x - 8, y + 5);
    ctx.fill();
  }
  ctx.globalAlpha = 1;
}

// drawCrossings redraws, dashed and on top, the stretches of wires that run
// behind a box other than their own ends, so a wire never vanishes. Wires
// are axis-aligned, so each crossing is a clipped segment.
function drawCrossings(now) {
  const boxes = [...allAgents()].filter(b => alphaOf(b, now) > 0).map(b => [b, rect(b)]);
  ctx.lineWidth = 1.5;
  ctx.setLineDash([3, 4]);
  for (const sc of scenes.values()) {
    for (const c of sc.agents.values()) {
      const p = c.parent && sc.agents.get(c.parent);
      if (!p) continue;
      const path = wire(p, c);
      ctx.globalAlpha = alphaOf(c, now) * 0.9;
      ctx.strokeStyle = isWireSelected(c) ? C.ink : C.dim;
      ctx.beginPath();
      for (let i = 1; i < path.length; i++) {
        const [ax, ay] = path[i - 1], [bx, by] = path[i];
        for (const [b, r] of boxes) {
          if (b === p || b === c) continue;
          if (ay === by && ay > r.y && ay < r.y + r.h) {
            const x0 = Math.max(Math.min(ax, bx), r.x), x1 = Math.min(Math.max(ax, bx), r.x + r.w);
            if (x1 > x0) { ctx.moveTo(x0, ay); ctx.lineTo(x1, ay); }
          } else if (ax === bx && ax > r.x && ax < r.x + r.w) {
            const y0 = Math.max(Math.min(ay, by), r.y), y1 = Math.min(Math.max(ay, by), r.y + r.h);
            if (y1 > y0) { ctx.moveTo(ax, y0); ctx.lineTo(ax, y1); }
          }
        }
      }
      ctx.stroke();
    }
  }
  ctx.setLineDash([]);
  ctx.globalAlpha = 1;
}

// Packets hop along the wire one character cell at a time.
function drawPackets(sc, now) {
  for (const p of sc.packets) {
    const a = sc.agents.get(p.from), b = sc.agents.get(p.to);
    const forward = a.parent !== b.id;
    const path = forward ? wire(a, b) : wire(b, a);
    const len = pathLen(path);
    const prog = (now - p.t0) / PACKET_MS;
    const d = Math.floor((forward ? prog : 1 - prog) * len / CW) * CW;
    ctx.fillStyle = p.color;
    for (let i = 2; i >= 0; i--) {
      const [x, y] = pointOn(path, Math.max(0, Math.min(len, d - (forward ? i : -i) * CW)));
      ctx.globalAlpha = i ? 0.35 / i : 1;
      ctx.fillRect(x - 3.5, y - 3.5, 7, 7);
    }
  }
  ctx.globalAlpha = 1;
}

function text(s, x, y, color, glow) {
  ctx.fillStyle = color;
  if (glow) { ctx.shadowColor = color; ctx.shadowBlur = 3; }
  ctx.fillText(s, x, y);
  ctx.shadowBlur = 0;
}

// drawGhost puts a's ghost on the top border at x, bobbing gently, or the
// cross while the ghost is armed.
function drawGhost(a, x, y, now) {
  const size = 8 * GHOST_PX;
  const armed = now - (a.armedAt || -Infinity) < ARM_MS;
  const bob = reduceMotion || armed ? 0 : Math.round(Math.sin(now / 400));
  const top = y - size / 2 + bob;
  a.ghostHit = { x: x - 3, y: y - size / 2 - 2, w: size + 6, h: size + 4 };
  ctx.fillStyle = C.bg;
  ctx.fillRect(a.ghostHit.x, a.ghostHit.y, a.ghostHit.w, a.ghostHit.h);
  ctx.fillStyle = armed ? C.err : C.ink;
  (armed ? CROSS : GHOST).forEach((row, r) => {
    for (let c = 0; c < row.length; c++) if (row[c] === '#') ctx.fillRect(x + c * GHOST_PX, top + r * GHOST_PX, GHOST_PX, GHOST_PX);
  });
}

// typed reveals text one character at a time after it appears.
function typed(s, since, now) {
  if (reduceMotion) return s;
  const n = Math.floor(((now - since) / HOLD.typing) * Math.max(8, s.length));
  return n >= s.length ? s : s.slice(0, Math.max(0, n));
}

function drawBox(a, now) {
  const alpha = alphaOf(a, now);
  if (alpha <= 0) return;
  const active = isActive(a, now);
  const sel = isSelected(a.sc, a.id);
  const col = a.done ? C.dim : C.ink;
  const { x, y, w, h } = rect(a);
  const cols = Math.floor((w - 2 * PAD) / CW);
  ctx.globalAlpha = alpha;
  ctx.font = `${FONT_PX}px ${MONO}`;
  ctx.textAlign = 'left';
  ctx.textBaseline = 'alphabetic';

  ctx.fillStyle = C.bg;
  ctx.fillRect(x, y, w, h);
  ctx.strokeStyle = active ? C.dim : C.rule;
  ctx.lineWidth = 1;
  ctx.setLineDash(a.done ? [4, 4] : []);
  ctx.strokeRect(x + 0.5, y + 0.5, w - 1, h - 1);
  ctx.setLineDash([]);
  // Corner brackets.
  ctx.strokeStyle = col;
  ctx.lineWidth = 2;
  const k = 10;
  ctx.beginPath();
  for (const [cx, cy, dx, dy] of [[x, y, 1, 1], [x + w, y, -1, 1], [x, y + h, 1, -1], [x + w, y + h, -1, -1]]) {
    ctx.moveTo(cx + dx * k, cy); ctx.lineTo(cx, cy); ctx.lineTo(cx, cy + dy * k);
  }
  ctx.stroke();

  // Title set into the top border; inverse video when selected.
  const title = ` ${a.name} `;
  const status = a.done ? ` gone ${elapsed(a.doneAt, true)} ` : active ? ` ${reduceMotion ? '*' : SPINNER[Math.floor(now / 90) % SPINNER.length]} ${elapsed(a.bornWall)} ` : ` idle ${elapsed(a.lastAt, true)} `;
  const tw = title.length * CW, sw = status.length * CW;
  ctx.fillStyle = sel ? col : C.bg;
  ctx.fillRect(x + 16, y - LINE / 2, tw, LINE);
  text(title, x + 16, y + 4, sel ? C.bg : col, !sel);
  ctx.fillStyle = C.bg;
  ctx.fillRect(x + w - 16 - sw, y - LINE / 2, sw, LINE);
  text(status, x + w - 16 - sw, y + 4, active ? C.ink : C.dim, false);
  // Two rules either side of the top border mark it as the drag handle.
  const g0 = x + 16 + tw + 8, g1 = x + w - 16 - sw - (a.done ? 8 * GHOST_PX + 14 : 0) - 8;
  if (g1 > g0) {
    ctx.strokeStyle = hoverBar === a || (drag && drag.move && drag.move.a === a) ? C.ink : C.dim;
    ctx.lineWidth = 1;
    ctx.beginPath();
    for (const dy of [-3.5, 3.5]) { ctx.moveTo(g0, y + dy); ctx.lineTo(g1, y + dy); }
    ctx.stroke();
  }
  if (a.done) drawGhost(a, x + w - 16 - sw - 8 * GHOST_PX - 6, y, now);
  // A gone subagent keeps its log readable but recedes.
  ctx.globalAlpha = alpha * (a.done ? 0.55 : 1);

  let row = y + PAD + LINE;
  const line = (s, color, glow) => { text(clip(s, cols), x + PAD, row, color, glow); row += LINE; };
  if (a.id !== 'main') line(a.label || '—', C.dim);
  line(`${shortModel(a.model)}  ctx ${tok(a.ctx)}  out ${tok(a.out)}  calls ${a.calls}`, C.dim);

  const n = logRows(a);
  a.scroll = Math.min(a.scroll, Math.max(0, a.log.length - n));
  const rows = a.log.slice(Math.max(0, a.log.length - n - a.scroll), a.log.length - a.scroll);
  a.rowsTop = row - LINE + 4;
  drawScrollbar(a, x + w - 4, a.rowsTop, n * LINE, n, now);
  a.rowIDs = rows.map(t => t.id);
  for (let i = 0; i < n; i++) {
    const t = rows[i];
    if (!t) { line('·', C.rule); continue; }
    const running = !t.end;
    const glyph = running ? '▸' : t.stale ? '?' : t.error ? '✗' : '✓';
    const color = running ? C.ink : t.stale ? C.dim : t.error ? C.err : C.ok;
    const dur = running ? elapsed(t.start, true) : ((t.end - t.start) / 1000).toFixed(1) + 's';
    const body = clip(`${t.name.padEnd(6)} ${t.label}`, cols - 9);
    const shown = typed(body, t.start, now);
    if (isSelected(a.sc, t.id)) { ctx.fillStyle = C.rule; ctx.fillRect(x + 2, row - LINE + 5, w - 4, LINE); }
    text(glyph, x + PAD, row, color, running);
    text(shown, x + PAD + 2 * CW, row, running ? C.ink : C.dim, running);
    if (running && shown === body && (reduceMotion || Math.floor(now / 530) % 2 === 0)) {
      ctx.fillStyle = C.ink;
      ctx.fillRect(x + PAD + (3 + body.length) * CW, row - FONT_PX + 2, CW, FONT_PX);
    }
    ctx.textAlign = 'right';
    text(dur, x + w - PAD, row, C.dim, false);
    ctx.textAlign = 'left';
    row += LINE;
  }

  const m = a.msg;
  if (m) {
    const fresh = now - m.at < HOLD.msg;
    line(`${m.user ? '$' : '»'} ${typed(m.text, m.at, now)}`, m.user ? C.cyan : fresh ? C.ink : C.dim, fresh);
  }
  ctx.globalAlpha = 1;
}

// logRows is how many tool log rows a box shows; rows a taller box gains go
// to the log.
function logRows(a) {
  return (a.id === 'main' ? TOOL_ROWS.main : TOOL_ROWS.sub) + Math.floor((a.ext.t + a.ext.b) / LINE);
}

// drawScrollbar draws a thin thumb at x over a track of height h, placed by
// how far a's log is scrolled back. It shows only for a moment after a
// scroll, then fades.
function drawScrollbar(a, x, top, h, n, now) {
  const total = a.log.length;
  const age = now - a.scrolledAt;
  if (total <= n || age > SCROLL_SHOW + SCROLL_FADE) return;
  const fade = age < SCROLL_SHOW ? 1 : 1 - (age - SCROLL_SHOW) / SCROLL_FADE;
  const th = Math.max(8, h * n / total);
  const ty = top + (h - th) * (1 - a.scroll / (total - n));
  const keep = ctx.globalAlpha;
  ctx.globalAlpha = keep * fade * 0.8;
  ctx.fillStyle = C.ink;
  ctx.fillRect(x - 1.5, ty, 3, th);
  ctx.globalAlpha = keep;
}

// ---------------------------------------------------------------- timeline

// The timeline is text: one row per agent, one character cell per time slice.
function drawTimeline() {
  const nowWall = Date.now();
  const first = Math.min(...[...scenes.values()].map(sc => sc.first || nowWall), nowWall);
  const span = Math.min(TIMELINE_MAX_MS, Math.max(TIMELINE_MIN_MS, Math.ceil((nowWall - first) / 60e3) * 60e3));
  const from = nowWall - span;
  const labelCols = overview ? 32 : 24;
  const cols = Math.max(20, Math.floor(timelineEl.clientWidth / (CW * 12 / FONT_PX)) - labelCols - 1);
  const cell = span / cols;
  const rows = [];
  for (const sc of scenes.values()) {
    for (const [id, l] of sc.lanes) {
      if (sc.agents.has(id) || l.blocks.some(b => (b.e || nowWall) >= from)) rows.push([sc, id, l]);
    }
  }

  const out = [];
  for (const [sc, id, l] of rows.slice(0, overview ? 12 : 8)) {
    const cells = new Array(cols).fill(' ');
    const mark = (i, ch, prio) => {
      if (i < 0 || i >= cols) return;
      const cur = PRIO[cells[i]] || 0;
      if (prio >= cur) cells[i] = ch;
    };
    for (const b of l.blocks) {
      const end = b.kind === 'tool' ? (b.e || nowWall) : b.s;
      if (end < from) continue;
      const i0 = Math.floor((b.s - from) / cell), i1 = Math.floor((end - from) / cell);
      if (b.kind === 'tool') {
        for (let i = Math.max(0, i0); i <= Math.min(cols - 1, i1); i++) mark(i, b.error ? '╳' : b.e ? '▓' : '█', b.error ? 5 : 3);
      } else {
        mark(i0, b.kind === 'prompt' ? '$' : b.kind === 'message' ? '»' : '░', b.kind === 'think' ? 1 : 4);
      }
    }
    const name = overview ? `${sc.project.split('/').pop()} › ${l.name}` : l.name;
    const label = clip(name, labelCols - 1).padEnd(labelCols);
    out.push(`<span class="${sc.agents.has(id) ? '' : 'dim'}">${esc(label)}</span>${runs(cells.join(''))}`);
  }
  const axis = new Array(cols).fill(' ');
  for (let m = span / 60e3; m >= 0; m--) {
    const s = m ? `-${m}m` : 'now';
    const i = Math.min(cols - s.length, Math.round(((span - m * 60e3) / span) * cols) - (m ? 0 : s.length));
    for (let j = 0; j < s.length; j++) axis[i + j] = s[j];
  }
  out.push(`<span class="dim">${' '.repeat(labelCols)}${esc(axis.join(''))}</span>`);
  timelineEl.innerHTML = out.join('\n');
  document.getElementById('timeline-span').textContent = `last ${span / 60e3} min`;
}

const PRIO = { ' ': 0, '░': 1, '▓': 3, '█': 3, '»': 4, '$': 4, '╳': 5 };
const CELL_CLASS = { '█': 'run', '▓': 'tool', '╳': 'err', '$': 'cyan', '»': '', '░': 'dim' };

// runs wraps each run of identical cells in one span.
function runs(s) {
  let html = '';
  for (let i = 0; i < s.length;) {
    let j = i;
    while (j < s.length && s[j] === s[i]) j++;
    const cls = CELL_CLASS[s[i]];
    html += cls ? `<span class="${cls}">${s.slice(i, j)}</span>` : s.slice(i, j);
    i = j;
  }
  return html;
}

// ---------------------------------------------------------------- helpers

function tok(n) {
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n);
}
function shortModel(m) { return (m || '—').replace(/^claude-/, ''); }
function clip(s, n) { return s.length > n ? s.slice(0, n - 1) + '…' : s; }
function esc(s) {
  return String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);
}
// elapsed formats the time since a wall-clock time, or since an animation
// clock time when perf is set.
function elapsed(t, perf) {
  const ms = perf ? performance.now() - t : Date.now() - t;
  const s = Math.max(0, Math.round(ms / 1000));
  return s < 60 ? `${s}s` : s < 3600 ? `${Math.floor(s / 60)}m${String(s % 60).padStart(2, '0')}s` : `${Math.floor(s / 3600)}h${String(Math.floor((s % 3600) / 60)).padStart(2, '0')}m`;
}

// ---------------------------------------------------------------- detail card & header

// clock formats a wall-clock time as HH:MM:SS.
function clock(wall) {
  return new Date(wall).toTimeString().slice(0, 8);
}

function renderWireCard() {
  const c = selected.sc.agents.get(selected.id);
  const p = c && c.sc.agents.get(c.parent);
  if (!p) { closeCard(); return; }
  const items = xfersOf(p, c);
  const list = items.length
    ? `<ol class="xfers">${items.map(x => `<li><div class="dim">${x.down ? `▼ ${esc(p.name)} → ${esc(c.name)}` : `▲ ${esc(c.name)} → ${esc(p.name)}`} · ${x.kind} · ${clock(x.wall)}</div>${xferText(x)}</li>`).join('')}</ol>`
    : '<p class="dim">Nothing has passed between them yet.</p>';
  setCard(`<button aria-label="Close">x</button>
    <h2>${esc(p.name)} ⇄ ${esc(c.name)}</h2>
    ${c.label ? `<p>${esc(c.label)}</p>` : ''}
    <div class="scroll">${list}</div>`, true);
}

// xferText shows a transfer's text, folded to its first lines when long.
function xferText(x) {
  const lines = x.text.split('\n').length;
  if (lines <= 3 && x.text.length <= 240) return `<pre>${esc(x.text)}</pre>`;
  return `<details data-key="${esc(x.wall + x.kind + x.toolId)}"><summary>` +
    `<pre class="preview">${esc(x.text)}</pre><span class="more dim">▸ show all ${lines} lines</span><span class="less dim">▾ fold</span>` +
    `</summary><pre>${esc(x.text)}</pre></details>`;
}

// unfolded remembers which transfer texts are open, so a redraw of the card
// keeps them open.
const unfolded = new Set();
card.addEventListener('toggle', e => {
  const k = e.target.dataset.key;
  if (k) e.target.open ? unfolded.add(k) : unfolded.delete(k);
}, true);

// setCard shows html in the card, leaving it alone when nothing changed so a
// long history keeps its scroll position and text selection.
function setCard(html, wide) {
  card.classList.toggle('wide', wide);
  if (cardBody.dataset.html !== html) {
    cardBody.innerHTML = html;
    cardBody.dataset.html = html;
    cardBody.querySelector('button').onclick = closeCard;
    for (const d of cardBody.querySelectorAll('details[data-key]')) d.open = unfolded.has(d.dataset.key);
  }
  card.hidden = false;
}

// The card moves by its top border, like a box.
let cardDrag = null;
card.addEventListener('pointerdown', e => {
  if (!e.target.closest('.grip, h2')) return;
  const r = card.getBoundingClientRect();
  cardDrag = { dx: e.clientX - r.left, dy: e.clientY - r.top };
  card.setPointerCapture(e.pointerId);
  e.preventDefault();
});
card.addEventListener('pointermove', e => {
  if (!cardDrag) return;
  const r = card.getBoundingClientRect();
  const left = Math.min(innerWidth - 40, Math.max(40 - r.width, e.clientX - cardDrag.dx));
  const top = Math.min(innerHeight - 40, Math.max(0, e.clientY - cardDrag.dy));
  Object.assign(card.style, { left: left + 'px', top: top + 'px', right: 'auto' });
});
card.addEventListener('pointerup', () => { cardDrag = null; });

// Scrollbars in the card show while scrolling and fade a moment after.
card.addEventListener('scroll', e => {
  const el = e.target;
  el.classList.add('scrolling');
  clearTimeout(el.scrollTimer);
  el.scrollTimer = setTimeout(() => el.classList.remove('scrolling'), SCROLL_SHOW);
}, true);

function renderCard() {
  if (!selected) return;
  if (selected.wire) { renderWireCard(); return; }
  const { sc, id } = selected;
  const a = sc.agents.get(id);
  const t = sc.tools.get(id);
  const where = overview ? `<dt>session</dt><dd>${esc(sc.project)} ${esc(sc.id.slice(0, 8))}</dd>` : '';
  if (a) {
    const state = a.done ? `<span class="dim">gone ${elapsed(a.doneAt, true)} ago</span>` : isActive(a, performance.now()) ? 'working' : 'idle';
    setCard(`<button aria-label="Close">x</button>
      <h2>${esc(a.name)}</h2>
      ${a.label && a.id !== 'main' ? `<p>${esc(a.label)}</p>` : ''}
      <dl>
        ${where}
        <dt>state</dt><dd>${state}</dd>
        <dt>model</dt><dd>${esc(a.model || '—')}</dd>
        <dt>running for</dt><dd>${elapsed(a.bornWall)}</dd>
        <dt>context</dt><dd>${tok(a.ctx)}</dd>
        <dt>output</dt><dd>${tok(a.out)}</dd>
        <dt>tool calls</dt><dd>${a.calls}</dd>
      </dl>
      <div class="scroll"><ol>${a.log.slice().reverse().map(r => `<li class="${!r.end ? 'run' : r.error ? 'err' : 'ok'}">${!r.end ? '▸' : r.error ? '✗' : '✓'} ${esc(r.name)} ${esc(r.label)}</li>`).join('')}</ol></div>`, false);
  } else if (t) {
    const owner = sc.agents.get(t.agent);
    const status = !t.end ? '<span class="run">▸ running</span>' : t.error ? '<span class="err">✗ failed</span>' : '<span class="ok">✓ done</span>';
    const ms = (t.end || performance.now()) - t.start;
    setCard(`<button aria-label="Close">x</button>
      <h2>${esc(t.name)}</h2>
      ${t.label ? `<p>${esc(t.label)}</p>` : ''}
      <dl>
        ${where}
        <dt>status</dt><dd>${status}</dd>
        <dt>agent</dt><dd>${esc(owner ? owner.name : '—')}</dd>
        <dt>duration</dt><dd>${(ms / 1000).toFixed(1)}s</dd>
      </dl>`, false);
  } else {
    closeCard();
  }
}
function closeCard() { selected = null; card.hidden = true; }

function renderHeader() {
  let running = 0, subs = 0, lastWall = 0;
  for (const sc of scenes.values()) {
    for (const t of sc.tools.values()) if (!t.end) running++;
    for (const a of sc.agents.values()) if (a.id !== 'main' && !a.done) subs++;
    lastWall = Math.max(lastWall, sc.last);
  }
  if (overview) {
    statsEl.textContent = `sessions ${scenes.size} │ agents ${subs} │ tools ${running}`;
  } else {
    const sc = scenes.values().next().value;
    const main = sc && sc.agents.get('main');
    statsEl.textContent = `agents ${subs} │ tools ${running} │ ctx ${tok(main ? main.ctx : 0)}`;
  }
  if (statusEl.dataset.state !== 'offline') {
    const live = Date.now() - lastWall < 60e3;
    statusEl.dataset.state = live ? 'live' : 'idle';
    statusEl.lastElementChild.textContent = live ? 'LIVE' : lastWall ? `IDLE ${elapsed(lastWall)}` : 'NO SESSIONS';
  }
}

// ---------------------------------------------------------------- input

// corner returns the agent box corner under a screen point, as the agent and
// the directions that corner moves in (hx, hy: -1 left/up, 1 right/down).
function corner(sx, sy) {
  for (const a of allAgents()) {
    const r = rect(a);
    for (const [hx, hy] of [[-1, -1], [1, -1], [-1, 1], [1, 1]]) {
      const c = toScreen(hx < 0 ? r.x : r.x + r.w, hy < 0 ? r.y : r.y + r.h);
      if (Math.abs(sx - c.x) <= CORNER_HIT && Math.abs(sy - c.y) <= CORNER_HIT) return { a, hx, hy };
    }
  }
  return null;
}

// resizeTo moves the dragged corner to world point p. Edges never shrink
// below the layout size and stop short of any other box.
function resizeTo(rs, p) {
  const { a, hx, hy, from, ext0 } = rs;
  const e = { ...ext0 };
  const dx = p.x - from.x, dy = p.y - from.y;
  if (hx > 0) e.r = Math.max(0, ext0.r + dx); else e.l = Math.max(0, ext0.l - dx);
  if (hy > 0) e.b = Math.max(0, ext0.b + dy); else e.t = Math.max(0, ext0.t - dy);
  const left = a.x, right = a.x + BOX_W, top = a.y, bottom = a.y + boxH(a);
  const others = [...allAgents()].filter(b => b !== a).map(b => ({
    q: rect(b),
    gap: b.sc === a.sc && (b.parent === a.id || a.parent === b.id) ? WIRE_GAP : RESIZE_GAP,
  }));
  // Horizontal first against boxes sharing rows, then vertical against boxes
  // sharing columns with the new width.
  for (const { q, gap } of others) {
    if (!(top - e.t < q.y + q.h + gap && q.y < bottom + e.b + gap)) continue;
    if (hx > 0 && q.x >= right) e.r = Math.min(e.r, Math.max(0, q.x - gap - right));
    if (hx < 0 && q.x + q.w <= left) e.l = Math.min(e.l, Math.max(0, left - gap - (q.x + q.w)));
  }
  for (const { q, gap } of others) {
    if (!(left - e.l < q.x + q.w + gap && q.x < right + e.r + gap)) continue;
    if (hy > 0 && q.y >= bottom) e.b = Math.min(e.b, Math.max(0, q.y - gap - bottom));
    if (hy < 0 && q.y + q.h <= top) e.t = Math.min(e.t, Math.max(0, top - gap - (q.y + q.h)));
  }
  a.ext = e;
  cellsDirty = true;
}

// titleBarAt returns the agent whose top border, its drag handle, is under
// a screen point. Later boxes draw on top, so they win.
function titleBarAt(sx, sy) {
  const p = toWorld(sx, sy);
  let hit = null;
  for (const a of allAgents()) {
    const r = rect(a);
    if (p.x >= r.x && p.x <= r.x + r.w && Math.abs(p.y - r.y) <= LINE / 2) hit = a;
  }
  return hit;
}

// moveTo drags a box so the grabbed point follows world point p.
function moveTo(mv, p) {
  const { a, from, t0 } = mv;
  a.tx = a.x = t0.x + p.x - from.x;
  a.ty = a.y = t0.y + p.y - from.y;
  cellsDirty = true;
}

// ghostAt returns the finished agent whose ghost is under a screen point.
function ghostAt(sx, sy) {
  const p = toWorld(sx, sy);
  for (const a of allAgents()) {
    const g = a.done && a.ghostHit;
    if (g && p.x >= g.x && p.x <= g.x + g.w && p.y >= g.y && p.y <= g.y + g.h) return a;
  }
  return null;
}

// clickGhost arms a ghost, or closes its box when it is already armed.
function clickGhost(a) {
  const now = performance.now();
  if (now - (a.armedAt || -Infinity) < ARM_MS) {
    removeAgent(a);
    arrange();
  } else {
    a.armedAt = now;
  }
}

let hoverBar = null;

const CURSOR = { '-1,-1': 'nwse-resize', '1,1': 'nwse-resize', '1,-1': 'nesw-resize', '-1,1': 'nesw-resize' };

let drag = null;
canvas.addEventListener('pointerdown', e => {
  const c = corner(e.clientX, e.clientY);
  const resize = c && { ...c, from: toWorld(e.clientX, e.clientY), ext0: { ...c.a.ext } };
  const bar = !c && titleBarAt(e.clientX, e.clientY);
  const move = bar && { a: bar, from: toWorld(e.clientX, e.clientY), t0: { x: bar.tx, y: bar.ty } };
  if (resize) cam.auto = false;
  drag = { x: e.clientX, y: e.clientY, cx: cam.x, cy: cam.y, moved: false, resize, move };
  canvas.setPointerCapture(e.pointerId);
});
canvas.addEventListener('pointermove', e => {
  if (!drag) {
    const c = corner(e.clientX, e.clientY);
    const ghost = !c && ghostAt(e.clientX, e.clientY);
    hoverBar = c || ghost ? null : titleBarAt(e.clientX, e.clientY);
    const onWire = !c && !ghost && !hoverBar && !boxAt(e.clientX, e.clientY) && wireAt(e.clientX, e.clientY);
    canvas.style.cursor = c ? CURSOR[`${c.hx},${c.hy}`] : ghost || onWire || frameTitleAt(e.clientX, e.clientY) ? 'pointer' : hoverBar ? 'move' : '';
    return;
  }
  if (drag.resize) {
    drag.moved = true;
    resizeTo(drag.resize, toWorld(e.clientX, e.clientY));
    return;
  }
  const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
  if (Math.abs(dx) + Math.abs(dy) > 4) { drag.moved = true; cam.auto = false; if (!drag.move) canvas.classList.add('dragging'); }
  if (!drag.moved) return;
  if (drag.move) moveTo(drag.move, toWorld(e.clientX, e.clientY));
  else { cam.x = drag.cx - dx / cam.z; cam.y = drag.cy - dy / cam.z; }
});
canvas.addEventListener('pointerup', e => {
  canvas.classList.remove('dragging');
  if (drag && !drag.moved) {
    const g = ghostAt(e.clientX, e.clientY);
    if (g) clickGhost(g); else pick(e.clientX, e.clientY);
  }
  drag = null;
});
canvas.addEventListener('wheel', e => {
  e.preventDefault();
  // Over a box with more log than it shows, the wheel scrolls the log.
  const a = agentAt(e.clientX, e.clientY);
  if (a && a.log.length > logRows(a)) {
    const step = e.deltaMode === 1 ? e.deltaY : e.deltaY / 40;
    const rows = Math.sign(step) * Math.max(1, Math.round(Math.abs(step)));
    a.scroll = Math.min(a.log.length - logRows(a), Math.max(0, a.scroll - rows));
    a.scrolledAt = performance.now();
    return;
  }
  cam.auto = false;
  const before = toWorld(e.clientX, e.clientY);
  cam.z = Math.min(3, Math.max(0.1, cam.z * Math.exp(-e.deltaY * 0.0015)));
  const after = toWorld(e.clientX, e.clientY);
  cam.x += before.x - after.x;
  cam.y += before.y - after.y;
}, { passive: false });
canvas.addEventListener('dblclick', () => { cam.auto = true; });

// frameTitleAt returns the overview scene whose frame title is under a
// screen point.
function frameTitleAt(sx, sy) {
  if (!overview) return null;
  const p = toWorld(sx, sy);
  for (const sc of scenes.values()) {
    const r = sc.title;
    if (r && p.x >= r.x && p.x <= r.x + r.w && p.y >= r.y && p.y <= r.y + r.h) return sc;
  }
  return null;
}

// wireAt returns the child agent whose wire runs under a screen point. Wires
// from one parent share their trunk, so a click there goes to the wire that
// enters its box nearest the click's height.
function wireAt(sx, sy) {
  const p = toWorld(sx, sy);
  const reach = 6 / cam.z;
  let best = null, bestD = Infinity;
  for (const sc of scenes.values()) {
    for (const c of sc.agents.values()) {
      const par = c.parent && sc.agents.get(c.parent);
      if (!par) continue;
      const path = wire(par, c);
      for (let i = 1; i < path.length; i++) {
        const [ax, ay] = path[i - 1], [bx, by] = path[i];
        // Wire segments are axis-aligned, so the box around each is exact.
        if (p.x >= Math.min(ax, bx) - reach && p.x <= Math.max(ax, bx) + reach &&
            p.y >= Math.min(ay, by) - reach && p.y <= Math.max(ay, by) + reach) {
          const d = Math.abs(p.y - path[path.length - 1][1]);
          if (d < bestD) { best = c; bestD = d; }
          break;
        }
      }
    }
  }
  return best;
}

// agentAt returns the agent whose box is under a screen point; later boxes
// draw on top, so they win.
function agentAt(sx, sy) {
  const p = toWorld(sx, sy);
  let hit = null;
  for (const a of allAgents()) {
    const r = rect(a);
    if (p.x >= r.x && p.x <= r.x + r.w && p.y >= r.y - LINE / 2 && p.y <= r.y + r.h) hit = a;
  }
  return hit;
}

function boxAt(sx, sy) {
  return agentAt(sx, sy) !== null;
}

// pick opens the session under a frame title, or selects the tool row or
// agent box under a screen point, or else the wire there.
function pick(sx, sy) {
  const sc = frameTitleAt(sx, sy);
  if (sc) {
    location.href = `/session/${encodeURIComponent(sc.id)}`;
    return;
  }
  const p = toWorld(sx, sy);
  for (const a of allAgents()) {
    const r = rect(a);
    if (p.x < r.x || p.x > r.x + r.w || p.y < r.y - LINE / 2 || p.y > r.y + r.h) continue;
    const i = Math.floor((p.y - a.rowsTop) / LINE);
    selected = { sc: a.sc, id: a.rowIDs && i >= 0 && i < a.rowIDs.length ? a.rowIDs[i] : a.id };
    renderCard();
    return;
  }
  const c = wireAt(sx, sy);
  if (c) {
    selected = { sc: c.sc, id: c.id, wire: true };
    renderCard();
    return;
  }
  closeCard();
}

// ---------------------------------------------------------------- loop

function resize() {
  const dpr = devicePixelRatio || 1;
  const w = Math.round(canvas.clientWidth * dpr), h = Math.round(canvas.clientHeight * dpr);
  if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
  const bar = document.querySelector('.bar').getBoundingClientRect();
  const tl = document.getElementById('timeline-wrap').getBoundingClientRect();
  const before = `${view.w}x${view.h}`;
  // The hint sits on the timeline and can wrap, so the free area ends above it.
  const hint = document.getElementById('hint');
  hint.style.bottom = (canvas.clientHeight - tl.top + 8) + 'px';
  const floor = Math.min(tl.top, hint.getBoundingClientRect().top);
  Object.assign(view, { w: canvas.clientWidth, h: canvas.clientHeight, top: bar.bottom + 8, bottom: canvas.clientHeight - floor + 8 });
  // The best packing depends on the view's shape.
  if (overview && before !== `${view.w}x${view.h}`) arrange();
}
addEventListener('resize', resize);
resize();

let last = performance.now();
function frame(now) {
  const dt = now - last;
  last = now;
  update(now, dt);
  const dpr = devicePixelRatio || 1;
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  drawBackground();
  const o = toScreen(0, 0);
  ctx.setTransform(dpr * cam.z, 0, 0, dpr * cam.z, dpr * o.x, dpr * o.y);
  if (overview && SHOW_BORDERS) {
    // Recompute at most every 100 ms while a resize drags on.
    if (cellsDirty && now - cellsAt > 100) computeCells();
    drawCells();
  }
  for (const sc of scenes.values()) {
    if (overview) drawFrame(sc);
    drawWires(sc, now);
    drawPackets(sc, now);
    for (const a of sc.agents.values()) drawBox(a, now);
  }
  drawCrossings(now);
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  drawOverlay();
  requestAnimationFrame(frame);
}
requestAnimationFrame(frame);

setInterval(() => { renderHeader(); renderCard(); drawTimeline(); resize(); }, 500);

// ---------------------------------------------------------------- stream

// The tidy button counts down from TIDY_EVERY seconds and tidies at zero,
// over and over; clicking it pauses or resumes the countdown.
const TIDY_EVERY = 10;
const tidyBtn = document.getElementById('tidy');
let tidyLeft = TIDY_EVERY, tidyPaused = false;
function renderTidy() {
  tidyBtn.textContent = `tidy ${tidyPaused ? '-' : tidyLeft}`;
  tidyBtn.setAttribute('aria-pressed', String(tidyPaused));
}
tidyBtn.addEventListener('click', () => { tidyPaused = !tidyPaused; renderTidy(); });
setInterval(() => {
  if (tidyPaused) return;
  if (--tidyLeft <= 0) { tidy(); tidyLeft = TIDY_EVERY; }
  renderTidy();
}, 1000);

const stream = new EventSource(document.body.dataset.stream);
// After a reconnect the server replays every session again. Sessions in that
// first burst get a fresh layout together instead of piling up one by one.
let openedAt = 0;
stream.addEventListener('open', () => { scenes.clear(); closeCard(); statusEl.dataset.state = 'idle'; openedAt = performance.now(); });
stream.addEventListener('replay', e => {
  const m = JSON.parse(e.data);
  const sc = newScene(m.session, m.project);
  scenes.set(m.session, sc);
  for (const ev of m.events) apply(sc, ev, false);
  prune(sc, performance.now());
  // The packing fits the area the timeline leaves free, so fill the timeline
  // in and measure before laying out.
  drawTimeline();
  resize();
  if (performance.now() - openedAt < 2000) tidy(); else arrange();
  for (const a of sc.agents.values()) { a.x = a.tx; a.y = a.ty; }
  if (statusEl.dataset.state === 'offline') statusEl.dataset.state = 'idle';
  renderHeader();
});
stream.addEventListener('events', e => {
  const m = JSON.parse(e.data);
  const sc = scenes.get(m.session);
  if (sc) for (const ev of m.events) apply(sc, ev, true);
});
stream.addEventListener('gone', e => {
  const m = JSON.parse(e.data);
  if (selected && selected.sc.id === m.session) closeCard();
  scenes.delete(m.session);
  arrange();
});
stream.addEventListener('error', () => {
  statusEl.dataset.state = 'offline';
  statusEl.lastElementChild.textContent = stream.readyState === EventSource.CLOSED ? 'OFFLINE' : 'RECONNECTING';
});
