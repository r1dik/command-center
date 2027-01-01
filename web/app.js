"use strict";
const $ = (s, r = document) => r.querySelector(s);
const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text != null) n.textContent = text; return n; };
const svg = (tag, at) => { const n = document.createElementNS("http://www.w3.org/2000/svg", tag); for (const k in at) n.setAttribute(k, at[k]); return n; };
const set = (n, t) => { if (n.textContent !== t) n.textContent = t; }; // no repaint when nothing changed

const INFO = {
  "gpu.temp": ["Temperature", "°C"], "gpu.usage": ["GPU load", "%"], "gpu.power": ["Power", "W"], "gpu.fan": ["Fan", "%"], "gpu.clock": ["Clock", "MHz"],
  "gpu.vram_pct": ["Video memory", "%"], "gpu.vram_used_gb": ["Video memory used", "GB"], "cpu.usage": ["CPU load", "%"], "cpu.temp": ["Temperature", "°C"],
  "ram.pct": ["Memory", "%"], "ram.used_gb": ["Memory used", "GB"], "ram.total_gb": ["Memory installed", "GB"],
  "server.cpu": ["CPU load", "%"], "server.ram_pct": ["Memory", "%"], "app.mem_mb": ["This app", "MB"], "game.thread": ["Busiest game thread", "%"],
  "net.ping": ["Ping", "ms"], "net.loss": ["Lost packets", "%"], "cores.cache": ["Extra cache cores", "%"], "cores.fast": ["Faster cores", "%"],
};
const info = k => {
  if (INFO[k]) return INFO[k];
  if (k.startsWith("disk.")) return ["Drive " + k[5].toUpperCase(), "%"];
  if (k.startsWith("free.")) return ["Drive " + k[5].toUpperCase() + " free", "GB"];
  if (k.startsWith("fan.")) return [k.slice(4).replace(/_/g, " "), "RPM"];
  return [k, ""];
};
const fmt = v => v == null ? "–" : v >= 100 ? Math.round(v).toLocaleString() : v >= 10 ? String(Math.round(v)) : v.toFixed(1).replace(/\.0$/, "");
const COLORS = ["var(--s1)", "var(--s2)", "var(--s3)"];
const SPAN = 600000; // 10 minutes

let state = null, layout = { panels: [] }, arranging = false, dragging = false;
const hist = {}, live = new Map(); // id -> {key, node, update}

function toast(t) { const n = $("#toast"); n.textContent = t; n.hidden = false; clearTimeout(toast.t); toast.t = setTimeout(() => n.hidden = true, 5000); }
async function post(url, body) {
  const r = await fetch(url, { method: "POST", body: JSON.stringify(body ?? {}) });
  if (!r.ok) throw Error((await r.text()).trim() || "That didn't work");
  return r.json();
}
const attempt = f => async (...a) => { try { await f(...a); } catch (e) { toast(e.message); } };

function value(node, k, v) { node.replaceChildren(document.createTextNode(fmt(v))); if (v != null && info(k)[1]) node.append(el("small", "", info(k)[1])); }

// range picks the scale: percent and temperature get fixed ones, so small wobbles don't look dramatic
function range(keys) {
  const u = info(keys[0])[1];
  if (u === "%") return [0, 100];
  if (u === "°C") return [20, 100];
  let m = 0; for (const k of keys) for (const p of hist[k] || []) if (p.v > m) m = p.v;
  const s = 10 ** Math.floor(Math.log10(m || 1)); return [0, Math.ceil((m || 1) / s) * s];
}
function path(k, lo, hi, now, close) {
  const pts = (hist[k] || []).filter(p => p.t > now - SPAN);
  if (!pts.length) return "";
  const xy = p => (1000 - (now - p.t) / SPAN * 1000).toFixed(1) + " " + (100 - Math.min(1, Math.max(0, (p.v - lo) / (hi - lo))) * 100).toFixed(2);
  let d = "M" + pts.map(xy).join("L");
  if (close) d += `L1000 100L${xy(pts[0]).split(" ")[0]} 100Z`;
  return d;
}

const MAKE = {
  stat(p, body) {
    const [k, ...rest] = p.metrics, wrap = el("div", "stat"), left = el("div"), big = el("div", "big"), side = el("dl", "side");
    left.append(big, el("div", "lbl", info(k)[0]));
    const dds = rest.map(r => { const d = el("div"), dd = el("dd"); d.append(el("dt", "", info(r)[0]), dd); side.append(d); return dd; });
    const sp = el("div", "spark"), s = svg("svg", { viewBox: "0 0 1000 100", preserveAspectRatio: "none", "aria-hidden": "true" });
    const area = svg("path", { class: "area", fill: "var(--accent)" }), line = svg("path", { class: "line", stroke: "var(--accent)" });
    s.append(svg("line", { class: "gridline", x1: 0, x2: 1000, y1: 100, y2: 100 }), area, line); sp.append(s); wrap.append(left, side, sp); body.append(wrap);
    return st => {
      const m = st.metrics; value(big, k, m[k]);
      rest.forEach((r, i) => { dds[i].parentNode.hidden = m[r] == null; value(dds[i], r, m[r]); });
      const [lo, hi] = range([k]); area.setAttribute("d", path(k, lo, hi, st.time, true)); line.setAttribute("d", path(k, lo, hi, st.time));
    };
  },
  chart(p, body) {
    const c = el("div", "chart"), y = el("div", "yaxis"), plot = el("div", "plot"), lg = el("div", "legend"), x = el("div", "xaxis");
    const s = svg("svg", { viewBox: "0 0 1000 100", preserveAspectRatio: "none", role: "img", "aria-label": p.title + " over the last 10 minutes" });
    for (const g of [0, 50, 100]) s.append(svg("line", { class: "gridline", x1: 0, x2: 1000, y1: g, y2: g }));
    const ticks = [0, 50, 100].map(g => { const t = el("span"); t.style.top = g + "%"; y.append(t); return t; });
    const rows = p.metrics.map((k, i) => {
      const line = svg("path", { class: "line", stroke: COLORS[i] }); s.append(line);
      const d = el("div"), key = el("span", "key"), sw = el("i"), b = el("b"); sw.style.background = COLORS[i];
      key.append(sw, info(k)[0]); d.append(b, key); lg.append(d); return { k, line, b };
    });
    x.append(el("span", "", "10 min ago"), el("span", "", "now"));
    const cross = el("div", "cross"); cross.hidden = true; plot.append(s, cross); c.append(y, plot, lg, x); body.append(c);
    let now = 0;
    plot.onpointermove = e => {
      const r = plot.getBoundingClientRect(), f = (e.clientX - r.left) / r.width, t = now - (1 - f) * SPAN; let at = null;
      const out = rows.map(({ k }) => {
        const n = (hist[k] || []).reduce((a, q) => !a || Math.abs(q.t - t) < Math.abs(a.t - t) ? q : a, null);
        if (n && Math.abs(n.t - t) < 20000) { at = n.t; return `${info(k)[0]}  ${fmt(n.v)} ${info(k)[1]}`; }
      }).filter(Boolean);
      const tip = $("#tip"); cross.hidden = tip.hidden = !at; if (!at) return;
      cross.style.left = 100 * (1 - (now - at) / SPAN) + "%"; tip.textContent = [new Date(at).toLocaleTimeString(), ...out].join("\n");
      tip.style.left = Math.min(e.clientX + 16, innerWidth - tip.offsetWidth - 8) + "px"; tip.style.top = Math.min(e.clientY + 16, innerHeight - tip.offsetHeight - 8) + "px";
    };
    plot.onpointerleave = () => { cross.hidden = $("#tip").hidden = true; };
    return st => {
      now = st.time; const [lo, hi] = range(p.metrics), u = info(p.metrics[0])[1];
      [hi, (hi + lo) / 2, lo].forEach((v, i) => set(ticks[i], fmt(v) + (u === "%" ? "%" : u === "°C" ? "°" : "")));
      for (const { k, line, b } of rows) { line.setAttribute("d", path(k, lo, hi, now)); value(b, k, st.metrics[k]); }
    };
  },
  meters(p, body) {
    const box = el("div", "meters"); body.append(box); let was = "";
    return st => {
      const m = st.metrics, ks = p.metrics.flatMap(k => k.endsWith("*") ? Object.keys(m).filter(x => x.startsWith(k.slice(0, -1))).sort() : m[k] == null ? [] : [k]);
      if (ks.join() !== was || !box.firstChild) {
        was = ks.join();
        box.replaceChildren(...ks.map(k => { const d = el("div", "meter"), t = el("p"), b = el("div", "bar"); b.append(el("i")); t.append(el("span", "", info(k)[0]), el("span")); if (k.startsWith("disk.")) t.lastChild.before(sniffButton(k[5])); d.append(t, b); return d; }));
        if (!ks.length) box.append(el("p", "empty", p.metrics.every(k => k.startsWith("server.")) ? helperText(st) : "No readings yet"));
      }
      ks.forEach((k, i) => {
        const d = box.children[i], v = m[k], disk = k.startsWith("disk."), free = disk ? m["free." + k[5]] : null;
        const lv = !disk ? "" : v >= 95 ? "full" : v >= 85 ? "high" : ""; // drives only: busy memory is normal
        const cls = "meter " + lv; if (d.className !== cls) { d.className = cls; $(".warn", d)?.remove(); if (lv) d.querySelector("p").firstChild.after(warnMark(lv === "full" ? "Almost full" : "Filling up")); }
        set(d.querySelector("p").lastChild, (free == null ? "" : size(free) + " free, ") + fmt(v) + " " + info(k)[1]); $("i", d).style.width = Math.min(100, v) + "%";
      });
    };
  },
  services(p, body) {
    return listing(body, st => st.services, "Add services in Settings", s => [s.name, s.up, s.up ? s.ms + " ms" : s.info || "down"]);
  },
  containers(p, body) {
    return listing(body, st => st.containers, helperText, c => [c.name, c.state === "running", c.status], c => confirmButton("Restart", "Restarting", c.name + " restarted", "/api/restart/" + encodeURIComponent(c.name)));
  },
  amp(p, body) {
    return listing(body, st => st.servers, st => st.agent === "off" ? helperText(st) : st.agent !== "ok" && !st.agent.startsWith("Docker") ? st.agent : st.serverNote || "No servers in AMP yet",
      s => [s.name, s.state === "up" ? true : s.state === "failed" ? false : s.state, s.status],
      s => s.state === "busy" ? "" : s.state === "up" ? both(confirmButton("Restart", "Restarting", s.name + " is restarting", "/api/restart-server/" + encodeURIComponent(s.id), s.players), confirmButton("Stop", "Stopping", s.name + " is stopping", "/api/stop-server/" + encodeURIComponent(s.id), s.players))
        : confirmButton("Start", "Starting", s.name + " is starting", "/api/restart-server/" + encodeURIComponent(s.id)));
  },
  // Small while idle. When a game starts, or a page is opened by hand, the page takes the whole
  // dashboard and the header carries the stats and the music. A page that isn't up yet stays small.
  // With pagesByHand a starting game changes nothing, and a page opened by hand stays until it's closed.
  game(p, body) {
    let open = null, auto = false, was = {}, shown = "", starting = "", gone = 0;
    const go = (name, a) => { open = name; auto = a; gone = 0; if (state) update(state); };
    const start = async x => {
      if (starting) return; starting = x.name; go(x.name, false);
      try { await post("/api/start-app/" + encodeURIComponent(x.name)); const now = state.games.find(y => y.name === x.name); if (now) now.ready = true; } catch (e) { toast(e.message); }
      starting = ""; update(state);
    };
    const update = st => {
      const games = st.games || [], hand = !!layout.pagesByHand;
      for (const g of games) {
        if (g.running && !was[g.name] && !hand) { open = g.name; auto = true; }
        if (!g.running && was[g.name] && auto && open === g.name) open = !hand && games.find(x => x.running)?.name || null;
        was[g.name] = g.running;
      }
      // By hand, a page that isn't there is forgotten after two minutes, or it would open by itself whenever its app starts.
      if (!hand || !open || starting || games.find(x => x.name === open)?.ready) gone = 0; else { gone ||= st.time; if (auto || st.time - gone > 120000) { open = null; gone = 0; } }
      const g = games.find(x => x.name === open), full = !!g?.ready && !g.window; if (!g) open = null;
      const osrsHere = layout.panels.some(p => p.type === "osrs"), key = JSON.stringify(full ? [g.name, g.url] : [osrsHere, games.map(x => [x.name, x.window]), g?.window ? "" : g?.name, g?.canStart, starting, hand]);
      body.parentNode?.classList.toggle("playing", full); document.body.classList.toggle("game-open", full);
      if (key !== shown) {
        shown = key; showVolume(false); $("#grid").scrollTop = 0;
        if (full) { body.replaceChildren(); frame(body, { title: g.name }, g.url, "allow-scripts allow-same-origin allow-forms allow-popups allow-modals allow-downloads"); }
        else {
          const box = el("div", "launch");
          for (const x of games) { const b = el("button", "", "Open " + x.name); b.onclick = () => x.window ? popOut(x) : !state.games.find(y => y.name === x.name)?.ready && state.games.find(y => y.name === x.name)?.canStart ? start(x) : go(x.name, false); box.append(b); }
          if (osrsHere) { const b = el("button", "osrs-toggle"); b.onclick = osrsPress; box.append(b); }
          box.append(el("p", "hint", starting ? `Starting ${starting}. It opens here when it's ready.` : g && !g.window ? g.canStart ? `The ${g.name} app isn't open. Press Open ${g.name} to start it.` : `The ${g.name} page isn't answering at ${g.url}. Start its app yourself this once; after that the button can.` : games.length ? hand ? "Game pages open only when you press a button." : "Game pages open by themselves when the game starts." : "Add games in Settings")); body.replaceChildren(box);
        }
        placeRoom();
      }
      if (full) openTile("", false);
      gameBar(full ? g : null, st);
    };
    $("#close-game").onclick = () => go(null, false);
    return update;
  },
  tile: (p, body) => makeTile(p, body), // see tiles.js
  clock(p, body) { const t = el("div", "bigclock"); body.append(t); return () => set(t, time()); },
  note(p, body) { body.append(el("p", "note", p.text)); return () => {}; },
  web(p, body) { frame(body, p, p.url, "allow-scripts allow-same-origin allow-forms allow-popups"); return () => {}; },
  custom(p, body) {
    const f = frame(body, p, "/panel/" + p.id + "?" + Date.now(), "allow-scripts"); f.onload = () => state && f.contentWindow.postMessage(state, "*");
    return st => f.contentWindow?.postMessage(st, "*");
  },
};
const popOut = g => window.open(g.url, "cc_" + g.name.replace(/\W/g, ""), "popup,width=1600,height=1000");
const size = gb => gb >= 1000 ? (gb / 1024).toFixed(1) + " TB" : fmt(gb) + " GB";
function sniffButton(drive) {
  const b = el("button", "sniff", "SpaceSniffer"); b.title = `See what's filling drive ${drive.toUpperCase()}, as administrator`;
  b.onclick = attempt(async () => { b.disabled = true; b.textContent = "Opening"; try { await post("/api/sniff/" + drive); } finally { b.disabled = false; b.textContent = "SpaceSniffer"; } });
  return b;
}
function warnMark(t) {
  const w = el("span", "warn"), s = svg("svg", { viewBox: "0 0 16 16", "aria-hidden": "true" });
  s.append(svg("path", { d: "M8 2L15 14H1Z M8 6.5V10 M8 12v.2", fill: "none", stroke: "currentColor", "stroke-width": 1.6, "stroke-linejoin": "round", "stroke-linecap": "round" })); w.append(s, t); w.title = t; return w;
}
const helperText = st => st.agent === "off" ? "Open ServerHelper.exe on the server, then add its address and key in Settings" : st.agent === "ok" ? "No containers" : st.agent;
function frame(body, p, src, sandbox) { const f = el("iframe"); f.title = p.title || p.id; f.setAttribute("sandbox", sandbox); f.referrerPolicy = "no-referrer"; f.src = src; body.append(f); return f; }
// One click asks, the second does it.
function confirmButton(label, busy, done, url, players) {
  const b = el("button", "", label); let sure = 0; const reset = () => { sure = 0; b.textContent = label; b.className = ""; };
  b.onclick = attempt(async () => {
    if (!sure) { sure = 1; b.textContent = players ? `${label} with ${players} online?` : label + " now?"; b.className = "sure"; setTimeout(() => sure === 1 && reset(), 4000); return; }
    if (sure === 2) return;
    sure = 2; b.textContent = busy;
    try { await post(url); toast(done); } finally { reset(); }
  });
  return b;
}
const both = (...b) => { const s = el("span", "acts"); s.append(...b); return s; };
function mark(up) {
  if (typeof up === "string") { // neither good nor bad: stopped, or on its way
    const s = svg("svg", { viewBox: "0 0 16 16", class: "mark idle", role: "img", "aria-label": up === "busy" ? "Changing" : "Stopped" });
    s.append(up === "busy" ? svg("circle", { cx: 8, cy: 8, r: 5, fill: "none", stroke: "currentColor", "stroke-width": 2, "stroke-dasharray": "4 3" }) : svg("path", { d: "M4 8h8", stroke: "currentColor", "stroke-width": 2.2, "stroke-linecap": "round" })); return s;
  }
  const s = svg("svg", { viewBox: "0 0 16 16", class: "mark" + (up ? "" : " down"), role: "img", "aria-label": up ? "Up" : "Down" });
  s.append(svg("path", { d: up ? "M3 8.5l3.2 3.2L13 5" : "M4 4l8 8M12 4l-8 8", fill: "none", stroke: "currentColor", "stroke-width": 2.2, "stroke-linecap": "round", "stroke-linejoin": "round" })); return s;
}
function listing(body, get, empty, row, extra) {
  let was = null;
  return st => {
    const items = get(st) || [], rows = items.map(row), key = JSON.stringify([rows.map(r => r.slice(0, 2)), extra ? items.map(x => x.players) : 0, items.length ? 0 : typeof empty === "string" ? empty : empty(st)]);
    if (key !== was) {
      was = key;
      if (!items.length) { body.replaceChildren(el("p", "empty", typeof empty === "string" ? empty : empty(st))); return; }
      const ul = el("ul");
      items.forEach((it, i) => { const li = el("li"), n = el("span", "n", String(rows[i][0]).replace(/([a-z])([A-Z])/g, "$1\u200b$2")); n.title = rows[i][0]; li.append(mark(rows[i][1]), n); if (extra) li.append(extra(it)); li.append(el("span", "s")); ul.append(li); });
      body.replaceChildren(ul);
    }
    body.querySelectorAll(".s").forEach((n, i) => set(n, rows[i][2]));
  };
}

function render() {
  if (dragging) return;
  document.documentElement.style.setProperty("--accent", layout.accent);
  backdrop();
  tileLayers();
  const keep = new Set();
  for (const p of layout.panels) {
    if (p.in === "-") continue; // a tile that isn't folded
    keep.add(p.id);
    // a custom panel's source isn't in the layout, so any layout event reloads it
    const key = JSON.stringify([p.type, p.title, p.metrics, p.text, p.url, p.type === "custom" && layout.rev, p.panels]);
    let l = live.get(p.id);
    if (!l || l.key !== key) {
      const node = el("section", "panel is-" + p.type), body = el("div", "body"), tools = el("div", "tools"), rm = el("button", "", "Remove");
      if (p.title) node.append(el("h2", "", p.title));
      if (p.type === "tile") { rm.textContent = "Unfold"; rm.onclick = attempt(() => unfold(p.id)); } else rm.onclick = attempt(() => post("/api/remove/" + p.id)); tools.append(rm, el("i")); node.append(body, tools); node.dataset.id = p.id;
      l?.node.remove(); l = { key, node }; l.update = MAKE[p.type](p, body, l); live.set(p.id, l);
    }
    const home = homeOf(p); if (l.node.parentNode !== home) home.append(l.node);
    l.panel = p; put(l.node, p);
    if (state && !resting(p)) l.update(state);
  }
  for (const [id, l] of live) if (!keep.has(id)) { l.node.remove(); live.delete(id); }
  placeAgain(); tileOffer(); drawHeads();
}
// The small bar steps aside while a now playing panel is on screen.
function aroundPanels() {
  document.body.classList.toggle("np-shown", layout.panels.some(p => p.type === "media" && p.row <= 12) && !document.body.classList.contains("pop-whole"));
  $("#volume").hidden = !layout.panels.some(p => p.type === "mixer"); osrsButton();
}
// ---- header while a game page is open ----
const STRIP = [["gpu.temp", "GPU"], ["gpu.usage", ""], ["gpu.power", ""], ["cpu.usage", "CPU"], ["cpu.temp", ""], ["gpu.vram_pct", "Video memory"], ["ram.pct", "Memory"]];
function gameBar(g, st) {
  const bar = $("#game"); bar.hidden = !g; if (!g) return;
  if (!bar.firstChild) bar.append(el("b"), ...STRIP.map(() => el("span")));
  set(bar.firstChild, g.name);
  STRIP.forEach(([k, label], i) => { const s = bar.children[i + 1], v = st.metrics[k]; s.hidden = v == null; set(s, (label ? label + "  " : "") + fmt(v) + " " + info(k)[1]); });
}
// What holds the running game back, in the colors the load chart uses.
const BOUND = {
  cpu: ["CPU bound", "The processor is holding the game back: one of its threads is working nonstop while the graphics card has time to spare."],
  gpu: ["GPU bound", "The graphics card is holding the game back: it's working nonstop."],
  none: ["Not CPU or GPU bound", "Both have time to spare. Usually that's a frame cap, V-Sync or a menu."],
  idle: ["Loading or in a menu", "The graphics card has almost nothing to draw."],
};
function bound(b) {
  const n = $("#bound"); n.hidden = !b; if (!b) return;
  const [name, why] = BOUND[b.by], nums = `Graphics card ${fmt(b.gpu)}%, busiest game thread ${fmt(b.thread)}%`, tip = `${b.game}: ${why}\n${nums}`;
  if (n.className !== b.by) n.className = b.by; set(n.firstChild, name); set(n.lastChild, nums); if (n.title !== tip) n.title = tip;
}
function showVolume(on) { document.body.classList.toggle("mix-open", on); $("#volume").setAttribute("aria-pressed", on); }
$("#volume").onclick = () => showVolume(!document.body.classList.contains("mix-open"));
const put = (n, p) => { n.style.gridArea = `${p.row} / ${p.col} / span ${p.h} / span ${p.w}`; };

// ---- arrange ----
const beside = p => layout.panels.filter(q => q.id !== p.id && q.in === p.in); // on the same grid
const hit = (a, b) => a.col < b.col + b.w && b.col < a.col + a.w && a.row < b.row + b.h && b.row < a.row + a.h;
$("#stage").addEventListener("pointerdown", e => {
  const node = e.target.closest(".panel"); if (!arranging || !node || e.target.closest("button")) return;
  e.preventDefault(); const p = layout.panels.find(q => q.id === node.dataset.id), g = node.parentNode, gap = 10, pad = getComputedStyle(g), side = parseFloat(pad.paddingLeft) + parseFloat(pad.paddingRight), ends = parseFloat(pad.paddingTop) + parseFloat(pad.paddingBottom);
  const cw = (g.clientWidth - side + gap) / 24, rh = (g.clientHeight - ends + gap) / 12, resize = e.target.tagName === "I", start = { ...p }, x0 = e.clientX, y0 = e.clientY; let next = { ...p }, clash = false;
  dragging = true; node.setPointerCapture(e.pointerId); node.classList.add("moving");
  const clamp = (v, a, b) => Math.min(b, Math.max(a, v));
  const move = ev => {
    const dx = Math.round((ev.clientX - x0) / cw), dy = Math.round((ev.clientY - y0) / rh); next = { ...start };
    if (resize) { next.w = clamp(start.w + dx, 2, 25 - start.col); next.h = clamp(start.h + dy, 2, p.in ? 13 - start.row : 12); } else { next.col = clamp(start.col + dx, 1, 25 - start.w); next.row = clamp(start.row + dy, 1, p.in ? 13 - start.h : 60); }
    clash = beside(p).some(q => hit(next, q)); node.classList.toggle("clash", clash); put(node, next);
  };
  const end = attempt(async ev => {
    node.removeEventListener("pointermove", move); node.removeEventListener("pointerup", end); node.removeEventListener("pointercancel", end);
    node.classList.remove("moving", "clash"); dragging = false; let change = [next];
    if (ev.type === "pointercancel") change = [];
    else if (clash) { // dropped on one panel of the same size: trade places
      const on = beside(p).filter(q => hit(next, q)), o = on[0];
      const mid = q => [q.col + q.w / 2, q.row + q.h / 2], near = beside(p).filter(q => q.w === p.w && q.h === p.h).sort((a, b) => Math.hypot(mid(a)[0] - mid(next)[0], mid(a)[1] - mid(next)[1]) - Math.hypot(mid(b)[0] - mid(next)[0], mid(b)[1] - mid(next)[1]))[0];
      if (!resize && near && on.includes(near)) change = [{ ...p, col: near.col, row: near.row }, { ...near, col: start.col, row: start.row }];
      else { change = []; toast(`No room there: it overlaps ${o.title || o.id}`); }
    }
    try { if (change.length) await post("/api/layout", change.map(({ id, col, row, w, h }) => ({ id, col, row, w, h }))); } finally { render(); }
  });
  node.addEventListener("pointermove", move); node.addEventListener("pointerup", end); node.addEventListener("pointercancel", end);
});
$("#arrange").onclick = e => { arranging = !arranging; document.body.classList.toggle("arranging", arranging); e.target.setAttribute("aria-pressed", arranging); e.target.textContent = arranging ? "Done" : "Arrange"; };
$("#undo").onclick = attempt(() => post("/api/undo"));
$("#full").onclick = () => document.fullscreenElement ? document.exitFullscreen() : document.documentElement.requestFullscreen();
document.addEventListener("fullscreenchange", () => { $("#full").textContent = document.fullscreenElement ? "Exit full screen" : "Full screen"; });

// ---- now playing ----
const press = (what, body) => attempt(() => post("/api/media/" + what, body));
const PLAY = "M4 2.5v11L13 8z", PAUSE = "M4 3h3v10H4zM9 3h3v10H9z";
const by = n => [n.artist, n.app].filter(Boolean).join(" on ");
const playNow = n => Math.min(n.length || Infinity, n.position + (n.playing ? Math.max(0, Date.now() - n.positionAt) / 1000 : 0));
const mmss = s => { s = Math.floor(s); const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60, x = String(s % 60).padStart(2, "0"); return h ? `${h}:${String(m).padStart(2, "0")}:${x}` : `${m}:${x}`; };
function setArt(img, n) { const id = n?.art || ""; if (img.dataset.id !== id) { img.dataset.id = id; if (id) img.src = "/api/art/" + id; } img.hidden = !id; }
function media(n) {
  $("#media").hidden = !n;
  if (n) {
    set($("#song"), n.title); set($("#by"), by(n)); setArt($("#art"), n);
    $("#prev").disabled = !n.prev; $("#next").disabled = !n.next;
    $("#toggle").setAttribute("aria-label", n.playing ? "Pause" : "Play"); $("#toggle path").setAttribute("d", n.playing ? PAUSE : PLAY);
  }
  if (state) state.media = n;
  for (const l of live.values()) l.media?.(n);
}
for (const c of ["prev", "toggle", "next"]) $("#" + c).onclick = press(c);

// The cover's strongest color, darkened enough for white text.
function tintOf(img) {
  const c = document.createElement("canvas"), x = c.getContext("2d", { willReadFrequently: true }); c.width = c.height = 16; x.drawImage(img, 0, 0, 16, 16);
  const d = x.getImageData(0, 0, 16, 16).data; let r = 0, g = 0, b = 0, t = 0;
  for (let i = 0; i < d.length; i += 4) { const hi = Math.max(d[i], d[i + 1], d[i + 2]), w = 4 + hi - Math.min(d[i], d[i + 1], d[i + 2]); r += d[i] * w; g += d[i + 1] * w; b += d[i + 2] * w; t += w; }
  const k = Math.min(1, 130 / (Math.max(r, g, b) / t || 1)); return `rgb(${[r, g, b].map(v => Math.round(v / t * k)).join(" ")})`;
}
function icon(d, label, cls) { const b = el("button", cls), s = svg("svg", { viewBox: "0 0 16 16", "aria-hidden": "true" }); s.append(svg("path", { d })); b.append(s); b.setAttribute("aria-label", label); b.title = label; return b; }

MAKE.media = (p, body, live) => {
  const idle = el("p", "empty", "Nothing is playing. Start something in Spotify, YouTube or a browser and it shows up here.");
  const np = el("div", "np"), cover = el("div", "cover"), img = el("img"), text = el("div", "text"), chips = el("div", "chips"), title = el("div", "title"), artist = el("div", "artist"), album = el("div", "album");
  const seek = el("div", "seek"), bar = el("input"), t0 = el("span"), t1 = el("span"), ctl = el("div", "ctl");
  img.alt = ""; bar.type = "range"; bar.min = 0; bar.step = 1; bar.setAttribute("aria-label", "Position in the track"); cover.append(img); seek.append(bar, t0, t1);
  const sh = icon("M10.5 2.5h3v3M13.3 2.7L9.6 6.4M2.5 13.5l4-4M2.5 2.5l11 11M10.5 13.5h3v-3", "Shuffle", "mode"), pv = icon("M13 3v10L6 8zM3 3h2v10H3z", "Previous"), tg = icon(PLAY, "Play", "main"), nx = icon("M3 3v10l7-5zM11 3h2v10h-2z", "Next");
  const rp = icon("M11 1.5L13.5 4L11 6.5M13.5 4H5A2.5 2.5 0 0 0 2.5 6.500V8M5 14.5L2.5 12L5 9.5M2.5 12H11A2.5 2.5 0 0 0 13.5 9.5V8", "Repeat", "mode");
  const one = el("i", "one", "1"); rp.append(one);
  sh.onclick = press("shuffle"); pv.onclick = press("prev"); tg.onclick = press("toggle"); nx.onclick = press("next"); rp.onclick = press("repeat");
  ctl.append(sh, pv, tg, nx, rp); text.append(chips, title, artist, album, seek, ctl); np.append(cover, text); body.append(idle, np);
  let n = null, held = false, who = "";
  const fill = v => { bar.style.setProperty("--p", (n?.length ? 100 * v / n.length : 0) + "%"); set(t0, mmss(v)); };
  const tick = () => { if (!n || held || !n.length) return; const v = playNow(n); bar.value = v; bar.setAttribute("aria-valuetext", mmss(v)); fill(v); };
  bar.oninput = () => { held = true; fill(+bar.value); };
  bar.onchange = attempt(async () => { const v = +bar.value; n.position = v; n.positionAt = Date.now(); try { await post("/api/media/seek", { seconds: v }); } finally { held = false; } });
  img.onload = () => { try { body.parentNode.style.setProperty("--tint", tintOf(img)); } catch { } };
  live.media = m => {
    n = m ? { ...m } : null; idle.hidden = !!n; np.hidden = !n; body.parentNode?.classList.toggle("tinted", !!n?.art); if (!n) return;
    set(title, n.title); title.title = n.title; set(artist, n.artist); set(album, n.album && n.album !== n.title ? n.album : ""); setArt(img, n); cover.classList.toggle("none", !n.art);
    const key = JSON.stringify(n.players); if (key !== who) {
      who = key; const many = n.players.length > 1;
      chips.replaceChildren(...n.players.map(q => { const b = el(many ? "button" : "span", "chip", q.name); if (many) { b.setAttribute("aria-pressed", q.shown); b.title = q.playing ? "Playing" : "Paused"; b.onclick = press("use", { player: q.id }); } return b; }));
    }
    seek.hidden = !n.length; bar.max = Math.max(1, Math.round(n.length)); bar.disabled = !n.canSeek; set(t1, mmss(n.length)); pv.disabled = !n.prev; nx.disabled = !n.next;
    $("path", tg).setAttribute("d", n.playing ? PAUSE : PLAY); tg.setAttribute("aria-label", tg.title = n.playing ? "Pause" : "Play");
    sh.hidden = !n.canShuffle; sh.setAttribute("aria-pressed", n.shuffle); rp.hidden = !n.canRepeat; rp.setAttribute("aria-pressed", n.repeat > 0); one.hidden = n.repeat !== 1; rp.title = ["Repeat is off", "Repeating this track", "Repeating the list"][n.repeat] || "Repeat";
    tick();
  };
  live.tick = tick;
  return st => live.media(st.media);
};
setInterval(() => { if (!document.hidden) for (const l of live.values()) if (l.tick && !document.body.classList.contains("game-open")) l.tick(); }, 1000);

// ---- volume mixer ----
const SPEAKER = "M2 6v4h2.5L8 13V3L4.500 6zM10.500 5.500a3.500 3.500 0 0 1 0 5M12.300 3.500a6.300 6.300 0 0 1 0 9".replace(/(\d)00\b/g, "$1");
const SILENT = "M2 6v4h2.5L8 13V3L4.5 6zM10.5 6l3.500 4M14 6l-3.500 4".replace(/(\d)00\b/g, "$1");
MAKE.mixer = (p, body, live) => {
  const desk = el("div", "desk"), empty = el("p", "empty", "No sound output found"), rows = new Map(), more = el("button", "more"); let all = false, order = ""; body.append(desk, empty);
  more.onclick = () => { all = !all; live.mixer(state?.mixer); };
  const channel = c => {
    const box = el("div", "chan"), out = el("output"), bar = el("input"), mute = icon(SPEAKER, "", "mute"), name = el("span"); mute.append(name);
    bar.type = "range"; bar.min = 0; bar.max = 100; box.append(out, bar, mute);
    const r = { box, held: false, until: 0, busy: false, want: null };
    // One request at a time; the latest position wins, so dragging stays smooth.
    const push = async () => { if (r.busy || r.want == null) return; r.busy = true; const v = r.want; r.want = null; try { await post("/api/mixer", { id: c.id, volume: v }); } catch (e) { toast(e.message); } r.busy = false; push(); };
    const show = v => { set(out, v + "%"); bar.style.setProperty("--p", v + "%"); };
    const move = v => { r.want = v; r.until = Date.now() + 1500; show(v); push(); };
    bar.oninput = () => move(+bar.value); // keys
    // Dragging is done here and not by the browser, which lets go or jumps when a page is scaled.
    let grab = 0;
    const at = e => { const b = bar.getBoundingClientRect(), t = b.width * .4; return (b.bottom - t / 2 - e.clientY) / Math.max(1, b.height - t) * 100; }; // t: the handle's height
    const drag = e => { const v = Math.round(Math.min(100, Math.max(0, at(e) + grab))); if (v !== +bar.value) { bar.value = v; move(v); } };
    const drop = () => { if (!r.held) return; r.held = false; r.until = Date.now() + 1500; live.mixer(state?.mixer); };
    bar.onmousedown = e => e.preventDefault();
    bar.onpointerdown = e => {
      if (e.button) return; e.preventDefault(); bar.focus({ preventScroll: true }); bar.setPointerCapture(e.pointerId); r.held = true;
      const off = +bar.value - at(e), b = bar.getBoundingClientRect(); grab = Math.abs(off) / 100 * b.height < b.width * .5 ? off : 0; drag(e); // on the handle it stays under the pointer
    };
    bar.onpointermove = e => { if (r.held) drag(e); }; bar.onpointerup = bar.onpointercancel = bar.onlostpointercapture = drop;
    box.onwheel = e => { e.preventDefault(); bar.value = +bar.value - Math.sign(e.deltaY) * 2; move(+bar.value); };
    mute.onclick = attempt(() => post("/api/mixer", { id: c.id, muted: !r.muted }));
    r.draw = c => {
      r.muted = c.muted; box.classList.toggle("muted", c.muted); box.classList.toggle("quiet", !c.active); set(name, c.name); box.title = c.name; bar.setAttribute("aria-label", c.name + " volume");
      $("path", mute).setAttribute("d", c.muted ? SILENT : SPEAKER); mute.setAttribute("aria-label", (c.muted ? "Unmute " : "Mute ") + c.name); mute.setAttribute("aria-pressed", c.muted);
      if (!r.held && Date.now() > r.until) { bar.value = c.volume; show(c.volume); }
    };
    return r;
  };
  live.mixer = list => {
    // Nothing is added, removed or moved while a slider is held.
    if ([...rows.values()].some(r => r.held)) { for (const c of list || []) rows.get(c.id)?.draw(c); return; }
    const full = list ||= []; if (!all) list = full.filter(c => c.recent); const hidden = full.filter(c => !c.recent).length;
    empty.hidden = list.length > 0; desk.hidden = !list.length;
    const ids = list.map(c => c.id), old = [...rows.keys()], now = JSON.stringify(ids);
    for (const c of list) { if (!rows.has(c.id)) rows.set(c.id, channel(c)); rows.get(c.id).draw(c); }
    for (const id of old) if (!ids.includes(id)) { rows.get(id).box.remove(); rows.delete(id); }
    if (now !== order) desk.append(...ids.map(id => rows.get(id).box), more); // keeps the order the app sends
    order = now;
    desk.classList.toggle("many", list.length > 6); more.hidden = !hidden; set(more, all ? "Show fewer" : `Show all (${hidden} more)`);
  };
  return st => live.mixer(st.mixer);
};

// ---- up next ----
function playMark() { const s = svg("svg", { viewBox: "0 0 16 16", class: "play-mark", "aria-hidden": "true" }); s.append(svg("circle", { cx: 8, cy: 8, r: 7.5 }), svg("path", { d: "M6.3 4.8v6.4L11.5 8z" })); return s; }
MAKE.upnext = (p, body) => {
  let was = "";
  return st => {
    const key = JSON.stringify([st.upNext, st.upNextNote]); if (key === was) return; was = key;
    if (!st.upNext?.length) { body.replaceChildren(el("p", "empty", st.upNextNote || "Checking")); return; }
    const shelf = el("div", "shelf"); shelf.tabIndex = 0; shelf.setAttribute("aria-label", "Up next");
    for (const n of st.upNext) {
      const card = el(n.video ? "button" : "div", "card"), pic = el("div", "pic"), text = el("div", "what-next"); card.title = n.video ? "Play " + n.title : n.title;
      if (n.poster) { const i = el("img"); i.alt = ""; i.loading = "lazy"; i.referrerPolicy = "no-referrer"; i.onerror = () => i.remove(); i.src = n.poster; pic.append(i); }
      if (n.percent) { const b = el("div", "bar"), f = el("i"); f.style.width = Math.min(100, n.percent) + "%"; b.append(f); pic.append(b); }
      text.append(el("b", "", n.title), el("span", "", n.line), el("span", n.new ? "fresh" : "", n.detail)); card.append(pic, text); shelf.append(card);
      if (!n.video) continue; pic.append(playMark());
      card.onclick = attempt(async () => {
        if ($(".opening", shelf)) return; const line = text.children[1], was = line.textContent; card.classList.add("opening"); line.textContent = "Opening";
        try { await post("/api/play", { video: n.video }); toast(`Playing ${[n.title, n.line.split(/,| and /)[0]].filter(Boolean).join(", ")} in your media app`); } finally { card.classList.remove("opening"); line.textContent = was; }
      });
    }
    shelf.onwheel = e => { if (!e.deltaX) { e.preventDefault(); shelf.scrollLeft += e.deltaY; } };
    body.replaceChildren(shelf);
  };
};

// ---- internet ----
// Whether it works, and if not, how far it gets.
const BLAME = (who, name) => ({ pc: "This PC", router: "Router", modem: "Modem", provider: name || "Provider" })[who] || "Not known";
const spell = s => s < 90 ? Math.max(1, Math.round(s)) + " s" : s < 5400 ? Math.round(s / 60) + " min" : (s / 3600).toFixed(1).replace(".0", "") + " h";
function dayTime(t) { const d = new Date(t), now = new Date(), days = Math.round((new Date(now.toDateString()) - new Date(d.toDateString())) / 864e5); return `${days === 0 ? "Today" : days === 1 ? "Yesterday" : days < 7 ? d.toLocaleDateString([], { weekday: "short" }) : d.toLocaleDateString([], { month: "short", day: "numeric" })} ${d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}`; }
MAKE.internet = (p, body) => {
  const box = el("div", "net"), says = el("p", "net-says"), why = el("p", "net-why"), way = el("ol", "net-way"), nums = el("dl", "side net-nums"), past = el("div", "net-past"), past2 = el("div", "net-drops"), word = el("b"), icon = el("span");
  says.append(icon, word); way.setAttribute("aria-label", "From this PC to the internet");
  const dds = ["Ping", "Jitter", "Lost"].map(t => { const d = el("div"), dd = el("dd"); d.append(el("dt", "", t), dd); nums.append(d); return dd; }); dds[1].parentNode.title = "How much the ping jumps around"; dds[2].parentNode.title = "In the last five minutes";
  const s = svg("svg", { viewBox: "0 0 900 100", preserveAspectRatio: "none", role: "img", "aria-label": "Ping over the last three hours" }), cap = el("div", "ends"), top = el("span"); cap.append(el("span", "", "3 h ago"), top, el("span", "", "now")); past.append(s, cap);
  box.append(says, why, way, nums, past, past2); body.append(box); let was = "", bars = [], scale = 50;
  s.onpointermove = e => {
    const r = s.getBoundingClientRect(), i = Math.min(89, Math.max(0, Math.floor((e.clientX - r.left) / r.width * 90))), b = bars[i], tip = $("#tip"); tip.hidden = !b || b[0] < 0; if (tip.hidden) return;
    const at = new Date((Math.floor(Date.now() / 12e4) - 89 + i) * 12e4).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
    tip.textContent = [at, b[2] >= 100 ? "No internet" : `Ping ${b[0]} ms, at most ${b[1]} ms`, b[2] > 0 && b[2] < 100 ? `${b[2]}% lost` : ""].filter(Boolean).join("\n");
    tip.style.left = Math.min(e.clientX + 16, innerWidth - tip.offsetWidth - 8) + "px"; tip.style.top = Math.min(e.clientY + 16, innerHeight - tip.offsetHeight - 8) + "px";
  };
  s.onpointerleave = () => $("#tip").hidden = true;
  return st => {
    const n = st.internet || { state: "checking", says: "Checking", steps: [], drops: [], bars: [] }, down = n.state === "down";
    set(word, down && n.since ? `${n.says} (${spell((Date.now() - n.since) / 1000)})` : n.says); set(why, n.why || ""); why.hidden = !n.why;
    set(dds[0], down || n.state === "checking" ? "–" : Math.round(n.ping) + " ms"); set(dds[1], down || n.state === "checking" ? "–" : n.jitter + " ms"); set(dds[2], n.state === "checking" ? "–" : n.loss + "%");
    const key = JSON.stringify([n.state, n.steps.map(x => [x.name, x.state, Math.round(x.ms)]), n.drops, n.week, n.bars, n.provider, new Date().getDate()]); if (key === was) return; was = key;
    box.className = "net " + n.state; body.parentNode?.classList.toggle("alarm", down);
    icon.replaceChildren(n.state === "ok" ? mark(true) : n.state === "checking" ? mark("busy") : down ? mark(false) : warnMark(""));
    way.replaceChildren(...n.steps.map(x => { const li = el("li", x.state), m = mark(x.state === "unknown" ? "off" : x.state === "ok"); m.setAttribute("aria-label", { ok: "Answers", bad: "Doesn't answer", unknown: "Not known" }[x.state]); li.append(m, el("span", "", x.name)); if (x.state === "ok") li.append(el("small", "", x.ms < 1 ? "under 1 ms" : Math.round(x.ms) + " ms")); return li; }));
    bars = n.bars || []; const most = Math.max(...bars.map(b => b[1]), 0); scale = [50, 100, 200, 500, 1000, 2000].find(x => x >= most) || 2000; set(top, `up to ${scale} ms`);
    // A bar's solid part is the usual ping, the pale part the worst one. Lost packets turn it orange, and red all the way up is no internet.
    const g = []; bars.forEach((b, i) => {
      if (b[0] < 0) return; const x = i * 10 + 1, h = v => Math.max(2, 100 * Math.min(1, v / scale)), draw = (c, v) => g.push(svg("rect", { class: c, x, width: 8, y: 100 - h(v), height: h(v) }));
      if (b[2] >= 100) { draw("none", scale); return; } const c = b[2] >= 50 ? "none" : b[2] > 0 ? "some" : "good"; draw(c + " worst", b[1]); draw(c, b[0]);
    }); s.replaceChildren(svg("line", { class: "gridline", x1: 0, x2: 900, y1: 100, y2: 100 }), ...g); past.hidden = !bars.length;
    past2.replaceChildren(el("h3", "", n.week ? `${count(n.week, "drop")} in seven days` : "No drops in seven days"), ...n.drops.map(d => { const r = el("div", "tick"), t = el("span", "", dayTime(d.from)); r.append(t, el("small", "", `${BLAME(d.who, n.provider)}, ${spell(d.secs)}`)); return r; }));
  };
};

// ---- this week's meals ----
// The recipes can only be read by the Recipe Box's own page, so it's opened out of sight for a moment,
// see meals.go. Never while a game runs.
let peek = null;
async function lookMeals(press) {
  if (peek) return; const was = state.meals?.at; if (state.meals) state.meals.due = false; peek = { frame: null }; if (state) for (const l of live.values()) if (l.panel?.type === "meals") l.update(state);
  const end = () => { clearInterval(peek?.timer); peek?.frame?.remove(); peek = null; if (state) for (const l of live.values()) if (l.panel?.type === "meals") l.update(state); };
  try {
    const { url } = await post("/api/meals/look"), f = el("iframe", "peek"), from = Date.now(); f.title = "Reading this week's meals"; f.tabIndex = -1; f.setAttribute("aria-hidden", "true"); f.setAttribute("sandbox", "allow-scripts allow-same-origin"); f.src = url; document.body.append(f); peek.frame = f;
    peek.timer = setInterval(() => { const m = state.meals; if (m?.at !== was || m?.trouble && Date.now() - from > 3000 || Date.now() - from > 45000) end(); }, 300);
  } catch (e) { end(); if (press) toast(e.message); }
}
const POT = "M2.5 7h11l-.8 5.2a1.5 1.5 0 0 1-1.5 1.3H4.8a1.5 1.5 0 0 1-1.5-1.3zM1 7h14M4 4.8h8M8 4.8V3";
MAKE.meals = (p, body) => {
  const head = el("div", "meal-head"), when = el("span"), note = el("span", "meal-note"), again = el("button", "", "Refresh"), shelf = el("div", "meal-shelf"), empty = el("p", "empty"); let was = "";
  head.append(when, note, again); body.append(head, shelf, empty); again.onclick = () => lookMeals(true); shelf.onwheel = e => { if (!e.deltaX && shelf.scrollWidth > shelf.clientWidth) { e.preventDefault(); shelf.scrollLeft += e.deltaY; } };
  return st => {
    const m = st.meals || { list: [] }; if (m.due && !peek && !st.gaming && !document.hidden) setTimeout(lookMeals);
    const start = m.weekOf && new Date(m.weekOf + "T00:00"), old = start && Date.now() - start > 7 * 864e5, busy = !!peek, key = JSON.stringify([m.weekOf, m.note, m.list, m.trouble, m.url, old, busy]); if (key === was) return; was = key;
    again.disabled = busy; set(again, busy ? "Reading" : "Refresh"); again.title = m.at ? "Read " + ago(m.at) : "";
    set(when, !start ? "" : old ? `From the week of ${onDay(m.weekOf)}. Nothing is planned for this week yet.` : `Week of ${onDay(m.weekOf)}`); when.hidden = !start; set(note, m.trouble && m.list.length ? m.trouble : old ? "" : m.note || "");
    head.hidden = !m.at && !m.trouble; empty.hidden = m.list.length > 0; shelf.hidden = !m.list.length; set(empty, m.trouble || (m.at ? "No meals are picked for this week." : busy ? "Reading your Recipe Box" : st.gaming ? "It reads your Recipe Box once your game is closed." : "Looking for your Recipe Box"));
    const open = () => m.url && window.open(m.url.replace(/\/$/, "") + "/#this-week", "cc_recipes", "popup,width=1200,height=1000");
    shelf.replaceChildren(...[...m.list].sort((a, b) => !!b.early - !!a.early || !!b.pot - !!a.pot).map(x => {
      const c = el(m.url ? "button" : "div", "meal"), pic = el("div", "meal-pic"), text = el("div", "meal-text"); c.title = m.url ? "Open your Recipe Box" : x.title; if (m.url) c.onclick = open;
      const pot = () => { const s = svg("svg", { viewBox: "0 0 16 16", "aria-hidden": "true" }); s.append(svg("path", { d: POT })); return s; };
      if (x.photo) { const i = el("img"); i.alt = ""; i.loading = "lazy"; i.referrerPolicy = "no-referrer"; i.onerror = () => i.remove(); i.src = x.photo; pic.append(i); } else if (x.pot) pic.append(pot());
      if (x.pot) { const t = el("span", "pot" + (x.early && !old ? " early" : "")); t.append(pot(), x.early ? "Start before work" : "Crock-Pot"); text.append(t); }
      text.append(el("b", "", x.title), el("span", "", [x.prep && x.prep + " prep", x.cook].filter(Boolean).join(", "))); c.append(pic, text); return c;
    }));
  };
};

// ---- Old School RuneScape ----
// One tab for each account. The numbers at the top follow along while you play; the rest is only
// drawn again when it changed, so an open list or a press is never pulled away.
const osrs = { now: { accounts: [] }, tab: "", open: new Set(), pick: {} };
const gp = n => { const a = Math.abs(n), s = n < 0 ? "-" : ""; return s + (a >= 999.5e6 ? +(a / 1e9).toFixed(2) + "B" : a >= 999500 ? +(a / 1e6).toFixed(1) + "M" : a >= 1000 ? Math.round(a / 1000) + "k" : String(a)); };
const ago = t => { const m = Math.round((Date.now() - t) / 60000); return m < 2 ? "just now" : m < 60 ? m + " min ago" : m < 1440 ? Math.round(m / 60) + " h ago" : m < 2880 ? "yesterday" : Math.round(m / 1440) + " days ago"; };
const lasts = s => { const m = Math.max(1, Math.round(s / 60)); return m < 60 ? m + " min" : m < 6000 ? `${Math.floor(m / 60)} h ${m % 60} min` : Math.round(m / 60) + " h"; };
const onDay = d => new Date(d + "T12:00").toLocaleDateString([], { month: "short", day: "numeric" });
const osrsLive = () => osrs.now.accounts.find(a => a.live);
// Follows you to another account when you start playing it.
function osrsNews(n) { const was = osrsLive()?.name; osrs.now = n; const is = osrsLive()?.name; if (is && is !== was) osrs.tab = is; osrsButton(); for (const l of live.values()) if (l.osrs && !resting(l.panel)) l.osrs(); }
// The button is in the game panel. With a game page open, or without a game panel, it's in the header,
// where it doubles as a strip with what you're training. Hidden until then, the panel opens in its own
// place, over what's there. Otherwise, and over a game page, it opens large.
function osrsButton() {
  const b = $("#osrs"), a = osrsLive(), s = a?.session, has = layout.panels.some(p => p.type === "osrs"), paged = document.body.classList.contains("game-open"), on = document.body.classList.contains("osrs-open");
  b.hidden = !has || !paged && layout.panels.some(p => p.type === "game"); if (!has) { if (on) showOSRS(false); return; }
  for (const t of document.querySelectorAll(".osrs-toggle")) { set(t, on ? "Close OSRS" : "Open OSRS"); t.setAttribute("aria-expanded", on); }
  const strip = a && paged;
  const t = !strip ? "OSRS" : [a.name, s?.skill && `${s.skill} ${s.level}`, s?.rate && gp(s.rate) + " XP/h", s?.eta && `${lasts(s.eta)} to ${s.level + 1}`].filter(Boolean).join("   ");
  set(b, t); b.title = "Old School RuneScape";
}
function showOSRS(on) {
  if (on) openTile("", false); document.body.classList.toggle("osrs-open", on); $("#osrs").setAttribute("aria-pressed", on); placeRoom();
  if (on) for (const l of live.values()) l.osrs?.();
}
// Returns the space it covers on the dashboard, if it opens in its own place.
function placeOSRS() {
  const c = document.body.classList, on = c.contains("osrs-open"), p = layout.panels.find(p => p.type === "osrs"), button = p?.in === "~", node = p && live.get(p.id)?.node;
  const here = on && button && innerWidth > 1100 && p.row + p.h <= 13 && !c.contains("game-open"); c.toggle("osrs-over", on && !here); if (here) $("#grid").scrollTop = 0;
  if (node) node.hidden = button && !on;
  return here && p;
}
function osrsPress(e) { if (e?.detail > 1) return; const on = !document.body.classList.contains("osrs-open"), a = osrsLive(); if (on && a) osrs.tab = a.name; showOSRS(on); }
$("#osrs").onclick = osrsPress;
addEventListener("keydown", e => { if (e.key === "Escape" && document.body.classList.contains("osrs-open") && !$("#settings").open) { showOSRS(false); ($("#osrs").hidden ? $(".osrs-toggle") : $("#osrs"))?.focus(); } });

function osrsBar(pct, label) { const b = el("div", "bar"), i = el("i"); i.style.width = pct + "%"; b.append(i); b.setAttribute("role", "progressbar"); b.setAttribute("aria-valuenow", Math.round(pct)); b.setAttribute("aria-label", label); return b; }
function osrsSection(title, side) { const s = el("section"), h = el("h3", "", title); if (side) h.append(el("span", "", side)); s.append(h); return s; }
// A list that remembers whether it was open.
function osrsFold(key, head, make) {
  const d = el("details"), s = el("summary"); s.append(...head); s.dataset.k = key; d.append(s); d.open = osrs.open.has(key);
  const fill = () => { if (d.children.length === 1) d.append(make()); }; if (d.open) fill();
  d.ontoggle = () => { d.open ? osrs.open.add(key) : osrs.open.delete(key); if (d.open) fill(); }; return d;
}
// Things the export knows tick themselves off; only the others can be pressed.
function osrsCheck(a, goal, part, p, extra) {
  const hand = p.hand, row = el(hand ? "label" : "div", (hand ? "check " : "") + "tick" + (p.done ? " done" : "")), text = el("span", "", p.text ?? p.title);
  if (hand) { const i = el("input"); i.type = "checkbox"; i.checked = p.done; i.dataset.k = [a.name, goal, part].join("/"); i.onchange = async () => { try { await post("/api/osrs/tick", { account: a.name, goal, part, done: i.checked }); } catch (e) { i.checked = !i.checked; toast(e.message); } }; row.append(i); }
  else { const m = mark(p.done ? true : "off"); m.setAttribute("aria-label", p.done ? "Done" : "Not done"); row.append(m); }
  row.append(text); const left = p.left || extra; if (left && !p.done) row.append(el("small", "", left)); return row;
}
function osrsParts(a, g) { const box = el("div", "parts"); if (g.note) box.append(el("p", "hint", g.note)); (g.parts || []).forEach((p, i) => box.append(osrsCheck(a, g.id, i, p))); return box; }
function osrsGoal(a, g) {
  const parts = g.parts || [], top = el("div", "goal"), p = el("p"), n = parts.filter(x => x.done).length; p.append(el("span", "", g.title), el("span", "", g.done ? "Done" : parts.length > 1 ? `${n} of ${parts.length}` : parts[0]?.left || Math.floor(g.pct) + "%"));
  top.append(p, osrsBar(g.pct, g.title)); if (g.done) top.classList.add("done");
  return osrsFold(a.name + "/" + g.id, [top], () => parts.length ? osrsParts(a, g) : (() => { const box = osrsParts(a, g); box.append(osrsCheck(a, g.id, -1, { text: "Done", hand: true, done: g.done })); return box; })());
}
function osrsGoals(a) {
  const main = a.goals.filter(g => !g.group); if (!main.length) return;
  const s = osrsSection("Goals"); s.append(...main.map(g => osrsGoal(a, g))); return s;
}
function osrsLists(a) {
  const by = Map.groupBy(a.goals.filter(g => g.group), g => g.group); if (!by.size) return;
  const all = [...by.values()].flat(), s = osrsSection("Checklist", `${all.filter(g => g.done).length} of ${all.length}`); s.className = "long";
  for (const [name, gs] of by) {
    const n = gs.filter(g => g.done).length, head = el("div", "goal"), p = el("p"); p.append(el("span", "", name), el("span", "", `${n} of ${gs.length}`)); head.append(p, osrsBar(100 * n / gs.length, name));
    s.append(osrsFold(a.name + "//" + name, [head], () => { const box = el("div", "parts"); for (const g of [...gs].sort((x, y) => x.done - y.done)) box.append(g.parts?.length > 1 ? osrsGoal(a, g) : osrsCheck(a, g.id, g.parts ? 0 : -1, g.parts ? { ...g.parts[0], text: g.title } : { title: g.title, hand: true, done: g.done }, g.note)); return box; }));
  }
  return s;
}
function osrsPick(a) {
  if (!a.pick) return; const s = osrsSection("Can't choose?"), out = el("p", "offer"), hint = el("p", "hint"), b = el("button", "", "Pick something for me"), from = () => a.goals.filter(g => !g.done);
  const show = () => { const g = from().find(x => x.id === osrs.pick[a.name]); out.hidden = hint.hidden = !g; if (g) { out.textContent = g.title; hint.textContent = [g.group, g.note].filter(Boolean).join(": "); b.textContent = "Something else"; } };
  b.dataset.k = a.name + "/pick"; b.onclick = () => { const l = from().filter(g => g.id !== osrs.pick[a.name]); if (!l.length) { toast("Everything on the list is done"); return; } osrs.pick[a.name] = l[Math.floor(Math.random() * l.length)].id; show(); };
  s.append(out, hint, b); show(); return s;
}
function osrsBank(a) {
  const days = a.days || [], moves = a.moves || []; if (!days.length && !moves.length) return;
  const s = osrsSection("Bank and gear", a.value ? gp(a.value) + " gp" : "");
  if (days.length > 1) {
    const vs = days.map(d => d.value), lo = Math.min(...vs), hi = Math.max(...vs), span = hi - lo || hi || 1, t = d => +new Date(d + "T12:00"), t0 = t(days[0].day), t1 = t(days.at(-1).day);
    const g = svg("svg", { viewBox: "0 0 1000 100", preserveAspectRatio: "none", role: "img", "aria-label": `From ${gp(vs[0])} to ${gp(vs.at(-1))}` }), box = el("div", "worth");
    g.append(svg("path", { class: "line", stroke: "var(--accent)", d: "M" + days.map(d => `${(1000 * (t(d.day) - t0) / (t1 - t0)).toFixed(1)} ${(95 - 90 * (d.value - lo) / span).toFixed(1)}`).join("L") }));
    const x = el("div", "ends"); x.append(el("span", "", `${onDay(days[0].day)}, ${gp(vs[0])}`), el("span", "", `${onDay(days.at(-1).day)}, ${gp(vs.at(-1))}`)); box.append(g); s.append(box, x);
  }
  if (moves.length) {
    s.append(el("p", "hint", `Biggest changes since ${onDay(a.movesFrom)}`));
    for (const m of moves) { const r = el("div", "tick"), v = el("small", m.value > 0 ? "up" : "down", (m.value > 0 ? "+" : "") + gp(m.value)); r.append(el("span", "", `${m.quantity > 0 ? "+" : ""}${m.quantity.toLocaleString()} ${m.name}`), v); s.append(r); }
  } else s.append(el("p", "hint", a.movesFrom ? `Nothing gained or lost since ${onDay(a.movesFrom)}.` : "Gains and losses show up after a day or two."));
  if (a.bankSeen) s.append(el("p", "hint", `Bank last opened ${ago(a.bankSeen)}`)); return s;
}
function osrsWishes(a) {
  if (!a.wishes?.length) return; const s = osrsSection("Upgrades", a.missing ? "" : gp(a.coins) + " in coins");
  for (const w of a.wishes) {
    const r = el("div", "wish" + (w.owned ? " done" : "")), p = el("p"), can = w.price && a.coins >= w.price;
    p.append(el("span", "", w.item), el("span", can && !w.owned ? "up" : "", w.owned ? "Owned" : !w.price ? "No price yet" : can ? gp(w.price) + ", you can afford it" : gp(w.price)));
    r.append(p); if (w.price && !w.owned) r.append(osrsBar(Math.min(100, 100 * a.coins / w.price), w.item)); if (w.note) r.append(el("small", "", w.note)); s.append(r);
  }
  return s;
}
function osrsNear(a) {
  if (!a.nearDiary?.length && !a.nearTasks?.length) return; const s = osrsSection("Closest to done");
  for (const d of a.nearDiary || []) { const r = el("div", "tick"); r.append(el("span", "", d.name + " diary"), el("small", "", d.of === d.done ? "ready to claim" : `${d.of - d.done} left of ${d.of}`)); s.append(r); }
  if (a.nearTasks?.length) s.append(osrsFold(a.name + "//tasks", [el("span", "dim", `${a.nearTier} combat achievements${a.pointsFor ? `, ${a.pointsLeft} points to the ${a.pointsFor} reward` : ""}`)], () => { const box = el("div", "parts"); for (const t of a.nearTasks) { const r = el("div", "tick"); r.append(el("span", "", t)); box.append(r); } return box; }));
  return s;
}
MAKE.osrs = (p, body, live) => {
  const tabs = el("div", "who-tabs"), nums = el("dl", "side nums"), now = el("p", "session"), main = el("div", "cols"), flow = el("div", "flow"), empty = el("p", "empty"); tabs.setAttribute("role", "tablist"); tabs.setAttribute("aria-label", "Accounts"); main.tabIndex = -1; main.append(flow);
  body.append(tabs, nums, now, main, empty); let was = "", heads = "";
  const NUMS = [["Total level", a => a.total.toLocaleString()], ["Combat", a => a.combat], ["XP today", a => gp(a.today)], ["XP this week", a => gp(a.week)], ["Coins", a => gp(a.coins)], ["Quests", a => a.quests[1] ? `${a.quests[0]} of ${a.quests[1]}` : "–"], ["Diaries", a => a.diaries[1] ? `${a.diaries[0]} of ${a.diaries[1]}` : "–"], ["Combat tasks", a => a.combats[1] ? `${a.combats[0]} of ${a.combats[1]}` : "–"]];
  const dds = NUMS.map(([t]) => { const d = el("div"), dd = el("dd"); d.append(el("dt", "", t), dd); nums.append(d); return dd; });
  const draw = () => {
    const as = osrs.now.accounts, a = as.find(x => x.name === osrs.tab) || osrsLive() || as[0]; empty.hidden = !!a; tabs.hidden = nums.hidden = now.hidden = main.hidden = !a;
    if (!a) { set(empty, osrs.now.note || "Looking for your accounts"); return; }
    osrs.tab = a.name; const hk = JSON.stringify([as.map(x => [x.name, x.live]), a.name]);
    if (hk !== heads) {
      heads = hk; const focus = tabs.contains(document.activeElement);
      tabs.replaceChildren(...as.map(x => { const b = el("button", x.live ? "on-now" : "", x.name); b.setAttribute("role", "tab"); b.setAttribute("aria-selected", x === a); b.tabIndex = x === a ? 0 : -1; if (x.live) b.title = "Playing now"; b.onclick = () => { osrs.tab = x.name; draw(); main.scrollTop = 0; }; return b; }));
      tabs.onkeydown = e => { const as = osrs.now.accounts, i = as.findIndex(x => x.name === osrs.tab), d = { ArrowRight: 1, ArrowLeft: -1 }[e.key]; if (d) { e.preventDefault(); osrs.tab = as[(i + d + as.length) % as.length].name; draw(); $("[aria-selected=true]", tabs).focus(); } }; if (focus) $("[aria-selected=true]", tabs).focus();
    }
    nums.hidden = !!a.missing; NUMS.forEach(([, f], i) => { if (!a.missing) set(dds[i], String(f(a))); }); dds[3].parentNode.title = a.weekFrom ? "Counted since " + onDay(a.weekFrom) : "";
    const s = a.session; set(now, a.missing ? osrs.now.note || "No export for this account yet. Log in once with the plugin on." : [a.kind && a.kind[0].toUpperCase() + a.kind.slice(1), !a.live ? "Last played " + ago(a.seen) : !s?.skill ? "Playing now" : s.rate ? `${s.skill} ${s.level}, ${gp(s.rate)} XP an hour${s.eta ? `, ${lasts(s.eta)} to ${s.level + 1}` : ""}` : `Training ${s.skill}`, a.live && s?.gained ? gp(s.gained) + " XP since logging in" : "", a.slayer && "Slayer: " + a.slayer].filter(Boolean).join("   ·   ")); now.classList.toggle("on-now", a.live);
    const { seen, session, today, week, live: l, bankSeen, ...rest } = a, turning = a.wheel && wheelNow(a.name, a.wheel), key = JSON.stringify([rest, turning && (turning.start || 1)]); if (key === was) return; was = key;
    const at = main.scrollTop, k = main.contains(document.activeElement) && document.activeElement.dataset.k;
    flow.replaceChildren(...[osrsWheel, osrsGoals, osrsPick, osrsWishes, osrsNear, osrsBank, osrsLists].map(f => f(a)).filter(Boolean));
    if (!a.goals.length && !a.wheel && !a.wishes) flow.append(el("p", "hint", "No goals yet. Load a goals file in Settings, under Games, or ask Claude to set some."));
    main.scrollTop = at; if (!k) return;
    let to = [...main.querySelectorAll("[data-k]")].find(n => n.dataset.k === k); if (k.includes("/wheel/")) { to ||= $(".hub", main); if (to?.ariaDisabled && !turning) to = $(".offer", main); } // to what the wheel drew
    to?.focus({ preventScroll: true });
  };
  const x = icon(IN, "Close OSRS", "osrs-x"); x.title = "Close (Esc)"; x.onclick = () => showOSRS(false); body.append(x);
  live.osrs = draw; draw(); let n = 0; return () => { if (++n % 15 === 0) draw(); }; // for the "min ago"
};
$("#osrs-pick").onclick = () => $("#osrs-file").click();
$("#osrs-file").onchange = async e => {
  const f = e.target.files[0], n = $("#osrs-note"); if (!f) return; n.textContent = "Loading";
  try { const r = await fetch("/api/osrs/import", { method: "POST", body: await f.text() }); if (!r.ok) throw Error((await r.text()).trim()); n.textContent = "Goals loaded for " + (await r.json()).names; } catch (x) { n.textContent = x.message; }
  e.target.value = "";
};

// ---- background ----
const STYLES = { blur: "blurred", clear: "clear", off: "off" };
let wall = { key: "", busy: "" };
// style and solid can be passed to preview a choice that isn't saved yet
function backdrop(style = layout.background, solid = style === "clear" ? layout.solidClear : layout.solidBlur) {
  const w = state?.wallpaper, on = !!w && style !== "off", root = document.documentElement.style;
  root.setProperty("--solid", (solid || 72) + "%");
  const show = () => { document.body.classList.toggle("wall", on && !!wall.key); document.body.classList.toggle("wall-clear", on && !!wall.key && style === "clear"); };
  if (!on) { show(); return; }
  const key = [w.id, style, innerWidth, innerHeight].join();
  if (key === wall.key) { show(); return; }
  if (key === wall.busy) return;
  wall.busy = key; if (wall.key) show(); // the old picture stays until the new one is ready
  still(w).then(([src, sw, sh]) => {
    if (wall.busy !== key) return;
    const W = Math.round(innerWidth * devicePixelRatio), H = Math.round(innerHeight * devicePixelRatio);
    // Work small and scale up when blurring: the result is the same and it's instant. A small
    // preview gets a light blur even in the clear style, or its pixels would show.
    const small = sw < 1000, blur = style === "blur" ? 7 : small ? 1 : 0, cw = style === "blur" ? 480 : small ? 1280 : W, ch = Math.round(cw * H / W);
    const c = document.createElement("canvas"), x = c.getContext("2d"), k = Math.max(cw / sw, ch / sh) * (blur ? 1.08 : 1); c.width = cw; c.height = ch;
    if (blur) x.filter = `blur(${blur}px)`;
    x.imageSmoothingQuality = "high"; x.drawImage(src, (cw - sw * k) / 2, (ch - sh * k) / 2, sw * k, sh * k);
    root.setProperty("--wall", `url(${c.toDataURL("image/jpeg", .9)})`); wall = { key, busy: "" }; backdrop();
  }).catch(() => { if (wall.busy === key) wall.busy = ""; });
}
// One frame of the wallpaper, whatever it is.
function still(w) {
  const url = "/api/wallpaper/" + w.id;
  const picture = u => new Promise((ok, no) => { const i = new Image(); i.onload = () => ok([i, i.naturalWidth, i.naturalHeight]); i.onerror = no; i.src = u; });
  if (w.kind !== "video") return picture(url);
  return new Promise((ok, no) => {
    const v = document.createElement("video"), t = setTimeout(no, 15000); v.muted = true; v.preload = "auto"; v.onerror = no;
    v.onloadedmetadata = () => { v.currentTime = Math.min(2, (v.duration || 0) / 2); };
    v.onseeked = () => { clearTimeout(t); v.videoWidth ? ok([v, v.videoWidth, v.videoHeight]) : no(); };
    v.src = url;
  }).catch(() => picture(url + "?preview")); // a format this window can't play
}
$("#backdrop").onclick = attempt(async () => {
  const order = ["blur", "clear", "off"], next = order[(order.indexOf(layout.background) + 1) % 3]; await post("/api/background/" + next);
  toast("Background " + STYLES[next]);
});
let resized; addEventListener("resize", () => { clearTimeout(resized); resized = setTimeout(() => backdrop(), 400); });

// ---- updates ----
let updating = false;
function offerUpdate(u) { const b = $("#update"); if (updating) return; b.hidden = !u; if (u) set(b, "Update to " + u.version); }
$("#update").onclick = attempt(async () => {
  const b = $("#update"), both = state.update; updating = b.disabled = true; set(b, "Updating");
  try { await post("/api/update"); toast(both.app ? "Updated. Command Center is reopening." : "Server helper updated"); } finally { updating = b.disabled = false; offerUpdate(state.update); }
});

$("#check").onclick = async () => {
  const b = $("#check"), t = $("#checked"); b.disabled = true; t.textContent = "Checking";
  try {
    const { update } = await post("/api/check-update"); if (state) state.update = update; offerUpdate(update);
    t.textContent = update ? `Version ${update.version} is ready. Close Settings and press Update at the top.` : "You have the newest version.";
  } catch (e) { t.textContent = "Couldn't check: " + e.message; } finally { b.disabled = false; }
};

// ---- what's slowing me down ----
// Read only while it's open. Rows keep their place while the pointer is on the list or a question is
// open, so nothing moves under a press.
const slow = { rows: new Map(), timer: 0, run: null };
const KIND = { game: "Your game", self: "This dashboard", guard: "Anti-cheat", windows: "Part of Windows", service: "Runs as a service" };
function slowRow(p) {
  const li = el("li"), text = el("div", "who"), name = el("b"), note = el("span"), cpu = el("span", "num"), mem = el("span", "num"), end = el("button", "", "Close"), ask = el("div", "ask"), r = { li, id: p.id, asking: false };
  text.append(name, note); end.setAttribute("aria-label", "Close " + p.name); ask.hidden = true; li.append(text, cpu, mem, end, ask);
  const stop = () => { r.asking = false; ask.hidden = true; ask.replaceChildren(); end.hidden = !!r.kind; };
  // Says what would be lost, and does it only on the second press.
  const question = (words, yes, force) => {
    r.asking = true; end.hidden = true; ask.hidden = false; const go = el("button", "sure", yes), no = el("button", "", force ? "Leave it" : "Keep it open"); no.onclick = () => { stop(); end.focus(); };
    go.onclick = async () => {
      go.disabled = no.disabled = true; go.textContent = force ? "Ending" : "Closing";
      try { const d = await post("/api/close-program", { id: p.id, force }); if (!d.left) { toast(name.textContent + " is closed"); li.remove(); slow.rows.delete(p.id); return; } question(d.says + " Ending it loses anything unsaved.", "End it now", true); }
      catch (e) { stop(); toast(e.message); }
    };
    ask.replaceChildren(el("p", "", words), go, no); no.focus();
  };
  end.onclick = () => question(r.lose, "Close it", false);
  r.draw = p => {
    r.kind = p.kind; r.lose = p.lose; set(name, p.name); name.title = p.name; set(note, KIND[p.kind] || ""); if (!r.asking) end.hidden = !!p.kind;
    set(cpu, p.cpu < .1 ? "0%" : p.cpu < 10 ? p.cpu.toFixed(1) + "%" : Math.round(p.cpu) + "%"); set(mem, p.memory < .1 ? "under 0.1 GB" : p.memory.toFixed(1) + " GB"); li.classList.toggle("busy", p.cpu >= 5 && !p.kind);
  };
  return r;
}
function slowDraw(l) {
  set($("#slow-says"), l.says); const list = $("#slow-list"), hold = list.matches(":hover") || list.contains(document.activeElement) || [...slow.rows.values()].some(r => r.asking);
  for (const p of l.programs) { if (!slow.rows.has(p.id)) { const r = slowRow(p); slow.rows.set(p.id, r); list.append(r.li); } slow.rows.get(p.id).draw(p); }
  const ids = l.programs.map(p => p.id); for (const [id, r] of slow.rows) if (!ids.includes(id) && !hold) { r.li.remove(); slow.rows.delete(id); }
  if (!hold) ids.forEach((id, i) => { const n = slow.rows.get(id).li; if (list.children[i] !== n) list.insertBefore(n, list.children[i]); });
}
async function slowLook(run) {
  if (slow.run !== run) return;
  if (!document.hidden) try { const r = await fetch("/api/programs"); if (!r.ok) throw 0; const l = await r.json(); if (slow.run === run) slowDraw(l); } catch { if (slow.run === run) set($("#slow-says"), "Couldn't read the list of programs."); }
  if (slow.run === run) slow.timer = setTimeout(slowLook, 3000, run);
}
function showSlow(on) {
  $("#slow").hidden = !on; $("#slow-open").setAttribute("aria-expanded", on); clearTimeout(slow.timer); slow.run = null; for (const r of slow.rows.values()) r.li.remove(); slow.rows.clear();
  if (on) { set($("#slow-says"), "Looking"); slowLook(slow.run = {}); }
}
$("#slow-open").onclick = () => showSlow($("#slow").hidden);
$("#slow-close").onclick = () => { showSlow(false); $("#slow-open").focus(); };
addEventListener("keydown", e => { if (e.key === "Escape" && !$("#slow").hidden && !$("#settings").open) $("#slow-close").click(); });

// ---- settings ----
const form = $("#form"), F = form.elements;
const solids = {};
// One page at a time. It opens on the page that was used last.
const tabs = [...document.querySelectorAll("#tabs [role=tab]")];
function openTab(t) {
  if (t.hidden) t = tabs[0];
  for (const x of tabs) { x.setAttribute("aria-selected", x === t); x.tabIndex = x === t ? 0 : -1; $("#" + x.getAttribute("aria-controls")).hidden = x !== t; }
  $("#pages").scrollTop = 0; return t;
}
for (const t of tabs) t.onclick = () => openTab(t);
$("#tabs").onkeydown = e => {
  const shown = tabs.filter(t => !t.hidden), i = shown.indexOf(e.target), n = shown.length;
  const to = { ArrowDown: i + 1, ArrowRight: i + 1, ArrowUp: i - 1 + n, ArrowLeft: i - 1 + n, Home: 0, End: n - 1 }[e.key];
  if (i < 0 || to == null) return; e.preventDefault(); openTab(shown[to % n]).focus();
};
openTab(tabs[0]);
// One list for each game that has a program to watch, then what to go back to and on which screen.
function colorForm(s) {
  const box = $("#colors"), games = (s.games || []).filter(g => g.exes.length), ps = s.colorProfiles || [], c = s.colors || {}; box.hidden = !games.length || !ps.length; if (box.hidden) return;
  const pick = (label, value, options, mark) => {
    const l = el("label", "row", label + " "), q = el("select"); mark(q);
    if (value && !options.some(o => o[0] === value)) options = [...options, [value, value + " (missing)"]];
    for (const [v, t] of options) { const o = el("option", "", t); o.value = v; q.append(o); } q.value = value || options[0][0]; l.append(q); return l;
  };
  const names = ps.map(p => [p.file, p.name && p.name.toLowerCase() !== p.file.toLowerCase().replace(/\.ic[cm]$/, "") && p.name.toLowerCase() !== p.file.toLowerCase() ? `${p.file} (${p.name})` : p.file]);
  $("div", box).replaceChildren(...games.map(g => pick(g.name, c.games?.[g.name], [["", "Don't change it"], ...names], q => q.dataset.game = g.name)),
    pick("Go back to", c.normal, [["", "Choose one"], ...names], q => q.dataset.normal = ""),
    pick("Screen", c.screen, [["", "Main screen" + (s.colorScreens?.find(x => x.main) ? ` (${s.colorScreens.find(x => x.main).name})` : "")], ...(s.colorScreens || []).filter(x => !x.main).map(x => [x.id, x.name])], q => q.dataset.screenPick = ""));
}
function clearForm(c) {
  const on = $("#clear-on"), box = $("#clear-apps"); on.checked = !!c?.on; $("#clear-note").textContent = c?.note || ""; $("#clear").dataset.state = c ? "ok" : "";
  box.replaceChildren(...(c?.apps || []).map(a => { const l = el("label", "check"), i = el("input"); i.type = "checkbox"; i.value = a.exe; i.checked = a.move; l.title = a.exe; l.append(i, " " + a.name); return l; }));
  on.onchange = () => box.hidden = !on.checked; on.onchange();
}
// ---- setup check ----
const SETUP = { ok: "Fine", warn: "Costs speed", tip: "Could be better", unknown: "Can't tell" };
function setupNote(list) {
  const n = $("#setup-note"), bad = (list || []).filter(x => x.state === "warn" && !x.ignored); n.hidden = !bad.length; if (!bad.length) return;
  const t = `${bad.length} ${bad.length === 1 ? "setting costs" : "settings cost"} speed`, tip = bad.map(x => x.title + ": " + x.detail).join("\n");
  if (n.dataset.t !== t) { n.dataset.t = t; n.replaceChildren(warnMark(t)); } n.title = tip;
}
function setupList(list) {
  if (state) state.setup = list; setupNote(list);
  const rank = x => x.ignored ? 4 : { warn: 0, tip: 1, unknown: 2, ok: 3 }[x.state], key = JSON.stringify(list), box = $("#setup"); if (box.dataset.key === key) return; box.dataset.key = key;
  box.replaceChildren(...[...list || []].sort((a, b) => rank(a) - rank(b)).map(x => {
    const li = el("li"), text = el("div"), acts = el("span", "do-acts"), bad = x.state === "warn" || x.state === "tip"; li.className = x.ignored ? "ignored" : "";
    const m = x.state === "ok" ? mark(true) : x.state === "warn" && !x.ignored ? warnMark("") : mark("off"); m.setAttribute("aria-label", x.ignored ? "Ignored" : SETUP[x.state]); m.setAttribute("role", "img"); m.removeAttribute("title");
    text.append(el("b", "", x.title), el("span", "", x.detail));
    const act = (label, what) => { const b = el("button", "", label); b.type = "button"; b.setAttribute("aria-label", `${label}: ${x.title}`); b.onclick = attempt(async () => { const r = await post("/api/setup/" + what, { id: x.id }); if (Array.isArray(r)) setupList(r); }); acts.append(b); };
    if (bad && x.canOpen && !x.ignored) act("Open", "open"); if (bad) act(x.ignored ? "Watch again" : "Ignore", x.ignored ? "watch" : "ignore");
    li.append(m, text, acts); return li;
  }));
  if (!list?.length) box.append(el("li", "", state?.bound || state?.gaming ? "It looks once your game is closed." : "Looking"));
}
async function lookSetup() { try { const r = await fetch("/api/setup"); if (r.ok) setupList(await r.json()); } catch { } }
$("#setup-note").onclick = () => { openTab($("#tab-setup")); $("#open-settings").click(); };
addEventListener("focus", () => { if ($("#settings").open && !$("#page-setup").hidden) lookSetup(); }); // back from Windows' own page
const HALVES = [["", "Let Windows decide"], ["cache", "Extra cache cores"], ["fast", "Faster cores"]];
// The games that have a choice or a page are shown, and whatever else is found on this PC is behind a button.
const twins = (a, b) => a.some(x => b.some(y => x.toLowerCase() === y.toLowerCase()));
function coreRow(g, listed, choice, note) {
  const box = $("#core-rows"), row = el("div"), l = el("label"), n = el("span", "", g.name), q = el("select"), names = [...box.querySelectorAll("select")];
  if (names.some(x => twins(x.game.exes, g.exes))) return names.find(x => twins(x.game.exes, g.exes));
  if (names.some(x => x.game.name === g.name)) g = { ...g, name: `${g.name} (${g.exes[0]})` };
  n.textContent = g.name; if (!listed) n.append(el("small", "", g.exes.join(", "))); l.title = g.exes.join(", ");
  for (const [v, t] of HALVES) { const o = el("option", "", t); o.value = v; q.append(o); }
  q.game = g; q.listed = listed; q.value = q.was = choice || ""; l.append(n, q); row.append(l); if (note) row.append(el("p", "hint", note)); $(listed || choice ? "#core-set" : "#core-rest").append(row); return q;
}
const showCore = q => $("#core-set").append(q.closest("#core-rows>div>div"));
function coreRest(open) {
  const all = $("#core-all"), rest = $("#core-rest"); if (!open) for (const q of rest.querySelectorAll("select")) if (q.value) showCore(q); // a new choice stays in sight
  const n = rest.children.length; all.hidden = !n; rest.hidden = !open; all.setAttribute("aria-expanded", open);
  all.textContent = open ? "Show fewer games" : `Show ${n} ${$("#core-set").children.length ? "more " : ""}${n === 1 ? "game" : "games"} on Let Windows decide`;
}
$("#core-all").onclick = () => coreRest($("#core-rest").hidden);
async function coreForm(s) {
  const c = s.cores || {}, add = $("#core-add"), look = $("#core-look"); $("#cores").dataset.state = c.state || ""; $("#tab-cores").hidden = !c.state;
  $("#core-set").replaceChildren(); $("#core-rest").replaceChildren(); coreRest(false); $("#core-more").hidden = c.state !== "ok"; look.textContent = "";
  $("#core-about").textContent = c.state === "ok" ? "Which is best depends on the game, so compare. Close the game first. Windows asks for permission when you save, and it can take a few minutes to count. It's a setting in AMD's own driver. The game itself is never touched, with or without anti-cheat."
    : "AMD's 3D V-Cache driver isn't installed, so this can't be set. It comes with AMD's chipset driver.";
  if (c.state !== "ok") return;
  for (const g of (s.games || []).filter(g => g.exes.length)) coreRow(g, true, c.games?.[g.name], c.notes?.[g.name]);
  for (const g of c.more || []) coreRow(g, false, c.games?.[g.name], c.notes?.[g.name]);
  const run = coreForm.run = {}; add.replaceChildren(new Option("Add another game", "")); look.textContent = "Looking for the games on this PC";
  let f = { games: [], running: [] }, failed = false; try { const r = await fetch("/api/found-games"); if (!r.ok) throw 0; f = await r.json(); } catch { failed = true; }
  if (coreForm.run !== run) return; // Settings was opened again meanwhile
  for (const g of f.games) coreRow(g, false);
  coreRest(!$("#core-rest").hidden);
  for (const e of f.running) if (![...$("#core-rows").querySelectorAll("select")].some(q => twins(q.game.exes, [e]))) add.append(new Option("Open now: " + e, e));
  add.append(new Option("Choose its program", "?"));
  look.textContent = failed ? "Couldn't look for games." : f.partly ? "A game is running, so some games may be missing. Close it and open Settings again." : "A game that isn't here? Add it above, by its program or while it's open.";
}
function addCoreGame(exe) {
  if (!/^[^\\/:*?"<>|]{1,96}\.exe$/i.test(exe)) { $("#core-look").textContent = "Choose the game's .exe file."; return; }
  const q = coreRow({ name: exe.slice(0, -4), exes: [exe] }, false); if ($("#core-rest").contains(q)) showCore(q); coreRest(!$("#core-rest").hidden); q.scrollIntoView({ block: "nearest" }); q.focus();
}
$("#core-add").onchange = e => { const v = e.target.value; e.target.value = ""; if (v === "?") $("#core-file").click(); else if (v) { addCoreGame(v); [...e.target.options].find(o => o.value === v)?.remove(); } };
$("#core-file").onchange = e => { const f = e.target.files[0]; e.target.value = ""; if (f) addCoreGame(f.name); }; // only its name is used
function previewWall() {
  const s = F.background.value; $("#solid-row").hidden = s === "off"; if (s !== "off") F.solid.value = solids[s];
  $("#pick").hidden = F.backgroundFrom.value !== "picture"; const w = state?.wallpaper;
  $("#wall-note").textContent = s === "off" ? "" : !w ? (F.backgroundFrom.value === "picture" ? "Choose a picture to use." : /waiting for the game/.test(state?.wallpaperNote) ? "Waiting for your game to close, then it takes a picture of the wallpaper." : "No Wallpaper Engine wallpaper found for this screen.")
    : `Showing ${w.title || "the picture"}${w.from === "preview" ? ", from its small preview, so Clear looks soft" : ""}.`;
  backdrop(s, solids[s]);
}
F.background.onchange = F.backgroundFrom.onchange = previewWall;
F.solid.oninput = () => { solids[F.background.value] = +F.solid.value; backdrop(F.background.value, +F.solid.value); };
$("#settings").addEventListener("close", () => backdrop());
$("#pick").onclick = () => $("#own").click();
$("#own").onchange = attempt(async () => {
  const f = $("#own").files[0]; $("#own").value = ""; if (!f) return;
  const b = await createImageBitmap(f).catch(() => { throw Error("That isn't a picture I can use"); }), k = Math.min(1, 3840 / b.width), c = document.createElement("canvas");
  c.width = Math.round(b.width * k); c.height = Math.round(b.height * k); c.getContext("2d").drawImage(b, 0, 0, c.width, c.height);
  const jpg = await new Promise(ok => c.toBlob(ok, "image/jpeg", .9)), r = await fetch("/api/background-picture", { method: "POST", body: jpg });
  if (!r.ok) throw Error((await r.text()).trim()); toast("Picture saved");
});
$("#open-settings").onclick = attempt(async () => {
  const s = await (await fetch("/api/settings")).json();
  for (const o of F.backgroundFrom.querySelectorAll("[data-screen]")) o.remove();
  for (const w of s.wallpapers || []) { const o = el("option", "", w.title); o.value = "wallpaper:" + w.key; o.dataset.screen = ""; F.backgroundFrom.add(o, F.backgroundFrom.options.length - 1); }
  for (const k of ["gameMode", "lhmUrl", "sniffer", "agentUrl", "trackerUrl", "recipeUrl", "background", "backgroundFrom", "osrsFolder"]) F[k].value = s[k] ?? "";
  const quiet = s.alwaysMuted || [], sounds = [...quiet, ...(state?.mixer || []).filter(c => c.id && c.id !== "system" && !quiet.some(q => q.id === c.id))].sort((a, b) => a.name.localeCompare(b.name));
  $("#muted div").replaceChildren(...sounds.map(c => { const l = el("label", "check"), i = el("input"); i.type = "checkbox"; i.value = c.id; i.checked = quiet.some(q => q.id === c.id); l.append(i, " " + c.name); return l; }));
  if (!sounds.length) $("#muted div").append(el("p", "hint", "Programs show up here once they've made a sound."));
  const op = layout.panels.find(p => p.type === "osrs"); F.osrsButton.checked = op?.in === "~"; F.osrsButton.parentNode.hidden = !op;
  colorForm(s); tileForm(); coreForm(s); clearForm(s.clear); setupList(state?.setup); lookSetup(); far.bad = ""; farAsk();
  if (!F.backgroundFrom.value) F.backgroundFrom.value = "wallpaper";
  for (const k of ["startup", "keepOffGPU", "keepOffVCache", "openPages"]) F[k].checked = s[k];
  F.games.value = (s.games || []).map(x => `${x.name} | ${x.exes.join(", ")} | ${x.url}${x.options ? " | " + x.options : ""}`).join("\n"); F.agentToken.value = ""; F.agentToken.placeholder = s.hasToken ? "Saved. Leave empty to keep it" : "";
  F.trackerKey.value = ""; F.trackerKey.placeholder = s.hasTrackerKey ? "Saved. Leave empty to keep it" : "";
  F.services.value = (s.services || []).map(x => `${x.name} | ${x.url}`).join("\n"); $("#form-error").textContent = ""; solids.blur = s.solidBlur; solids.clear = s.solidClear; previewWall();
  $("#checked").textContent = state ? `You have version ${state.version}${state.helperVersion ? `, and the server helper has ${state.helperVersion}` : ""}.` : ""; const t = openTab(tabs.find(t => t.tabIndex === 0)); $("#settings").showModal(); t.focus();
});
$("#save").onclick = async () => {
  const s = { services: F.services.value.split("\n").filter(l => l.trim()).map(l => { const i = l.indexOf("|"); return { name: l.slice(0, i < 0 ? l.length : i).trim(), url: i < 0 ? "" : l.slice(i + 1).trim() }; }) };
  s.games = F.games.value.split("\n").filter(l => l.trim()).map(l => { const [name = "", exes = "", ...u] = l.split("|"); return { name: name.trim(), exes: exes.split(",").map(x => x.trim()).filter(Boolean), url: (u[0] || "").trim(), options: u.slice(1).join(" ").trim() }; });
  for (const k of ["gameMode", "lhmUrl", "sniffer", "agentUrl", "agentToken", "trackerUrl", "trackerKey", "recipeUrl", "background", "backgroundFrom", "osrsFolder"]) s[k] = F[k].value.trim();
  for (const k of ["startup", "keepOffGPU", "keepOffVCache", "openPages"]) s[k] = F[k].checked;
  const box = $("#colors");
  if (!box.hidden) { s.colors = { screen: $("[data-screen-pick]", box).value, normal: $("[data-normal]", box).value, games: {} }; for (const g of box.querySelectorAll("[data-game]")) s.colors.games[g.dataset.game] = g.value; }
  s.alwaysMuted = [...document.querySelectorAll("#muted input:checked")].map(i => ({ id: i.value }));
  s.solidBlur = solids.blur; s.solidClear = solids.clear;
  const picks = [...document.querySelectorAll("#core-rows select")], b = $("#save");
  if ($("#cores").dataset.state === "ok") s.cores = { state: "ok", games: Object.fromEntries(picks.map(q => [q.game.name, q.value])), more: picks.filter(q => !q.listed && q.value).map(q => q.game) };
  if ($("#clear").dataset.state) s.clear = { on: $("#clear-on").checked, apps: [...document.querySelectorAll("#clear-apps input")].map(i => ({ exe: i.value, move: i.checked })) };
  b.disabled = true; $("#form-error").textContent = picks.some(q => q.value !== q.was) ? "Saving. Windows may ask for permission to change the cores." : "";
  try { await post("/api/settings", s); await saveTiles(); const op = layout.panels.find(p => p.type === "osrs"); if (op && F.osrsButton.checked !== (op.in === "~")) await post("/api/osrs/on-button", { on: F.osrsButton.checked }); $("#settings").close(); toast("Settings saved"); } catch (e) { $("#form-error").textContent = e.message; } finally { b.disabled = false; }
};
form.onsubmit = e => { if (e.submitter?.value !== "cancel") { e.preventDefault(); $("#save").click(); } };
$("#connect").onclick = async () => { const n = $("#form-error"); try { await post("/api/connect-claude"); n.textContent = ""; $("#settings").close(); toast("Connected. Quit and reopen the Claude app to finish."); } catch (e) { n.textContent = e.message; } };
$("#quit").onclick = attempt(async () => { await post("/api/quit"); window.close(); });

// ---- Claude from anywhere ----
// Everything here works at once; Save settings has nothing to do with it.
const far = { v: null, timer: 0, busy: "", bad: "" };
const farAsk = async () => { try { const r = await fetch("/api/remote"); if (r.ok && !far.busy) { far.v = await r.json(); farShow(); } } catch { } };
const since = t => { const m = Math.round((Date.now() - t) / 60000); return m < 1 ? "just now" : m < 60 ? m + " min ago" : m < 1440 ? Math.round(m / 60) + " h ago" : new Date(t).toLocaleDateString([], { month: "long", day: "numeric" }); };
async function farDo(what, busy, id) {
  far.busy = busy; far.bad = ""; farShow();
  try { far.v = await post("/api/remote/" + what, { id }); } catch (e) { far.bad = e.message; }
  far.busy = ""; if (far.bad) { const r = await fetch("/api/remote").catch(() => null); if (r?.ok) far.v = await r.json(); } farShow();
}
function farCopy(label, text, big) {
  const row = el("div", "copy"), t = el("output", big ? "big-code" : "", text), b = el("button", "", "Copy"); b.type = "button"; b.dataset.k = "copy " + label; b.setAttribute("aria-label", "Copy the " + label);
  b.onclick = async () => { try { await navigator.clipboard.writeText(text); b.textContent = "Copied"; } catch { getSelection().selectAllChildren(t); b.textContent = "Press Ctrl+C"; } setTimeout(() => b.textContent = "Copy", 2000); };
  row.append(t, b); return row;
}
function farShow() {
  const box = $("#far"), v = far.v; if (!v) return;
  const left = Math.max(0, Math.ceil((v.codeBy - Date.now()) / 60000)), sig = JSON.stringify([v, left, far.busy, far.bad, v.links.map(l => since(l.used || l.made))]);
  if (sig === far.sig) return; far.sig = sig; // nothing moves, and nothing is read out again, unless it changed
  const key = document.activeElement?.closest("#far") ? document.activeElement.dataset.k : null, up = v.state !== "off", out = [];
  const button = (text, run, cls) => { const b = el("button", cls, text); b.type = "button"; b.dataset.k = text; b.disabled = !!far.busy; b.onclick = run; return b; };
  const say = (t, cls = "hint") => { const p = el("p", cls, t); out.push(p); return p; };
  if (v.note) { const p = say(v.note, "far-note"); if (v.help) { const l = el("a", "", "Open Tailscale's page"); l.href = v.help; l.target = "_blank"; l.rel = "noreferrer"; p.append(" ", l); } }
  if (far.bad) say(far.bad, "far-note");
  if (far.busy) say(far.busy);
  else if (v.state === "opening") say("Opening the address. The first time, this can take a few minutes. You can close Settings meanwhile.");
  if (up && v.state === "on" && v.code) {
    const ol = el("ol", "far-steps"), step = (t, ...more) => { const li = el("li", "", t); li.append(...more); ol.append(li); };
    step("In Claude, open Customize, then Connectors, and press Add custom connector. Call it Command Center and paste this address:", farCopy("address", v.url));
    step("Press Connect there, and type this code on the page that opens:", farCopy("code", v.code, true), el("span", "hint", `Works once, for ${left} more ${left === 1 ? "minute" : "minutes"}. Don't share it.`));
    out.push(ol);
  }
  if (v.links.length) {
    const ul = el("ul", "far-links");
    v.links.forEach((l, i) => { const li = el("li"), d = el("div"); d.append(el("b", "", v.links.length > 1 ? `Claude ${i + 1}` : "Claude is connected"), el("span", "", `Added ${since(l.made)}${l.used ? `, last used ${since(l.used)}` : ""}${l.tool ? ` (${l.tool})` : ""}`));
      const b = button("Disconnect", () => farDo("disconnect", "Disconnecting", l.id)); b.dataset.k += l.id; li.append(d, b); ul.append(li); });
    out.push(ul);
  }
  const acts = el("div", "far-acts");
  if (up) { if (v.state === "on") acts.append(button(v.code ? "New code" : "Add Claude", () => farDo("pair", "Making a code"))); acts.append(button("Turn off", () => farDo("off", "Turning it off"))); }
  else { acts.append(button("Turn on", () => farDo("on", "Asking Tailscale for an address"), "primary")); if (v.on) acts.append(button("Turn off", () => farDo("off", "Turning it off"))); }
  out.push(acts);
  if (up && v.links.length) say("Turning it off shuts everyone out until you turn it on again. Disconnect ends one connection for good.");
  box.replaceChildren(...out); if (key) [...box.querySelectorAll("[data-k]")].find(n => n.dataset.k === key)?.focus();
}
setInterval(() => { if ($("#settings").open && !$("#page-claude").hidden && !document.hidden && !far.busy && !String(getSelection()) && (far.v?.state === "opening" || far.v?.code || Date.now() - far.timer > 4000)) { far.timer = Date.now(); farAsk(); } }, 2000);

// ---- live data ----
const time = () => new Date().toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
function tickClock() { set($("#clock"), time()); set($("#date"), new Date().toLocaleDateString([], { weekday: "long", month: "long", day: "numeric" })); }
tickClock(); setInterval(tickClock, 1000);
const es = new EventSource("/api/events");
es.addEventListener("history", e => { for (const k in hist) delete hist[k]; Object.assign(hist, JSON.parse(e.data)); });
es.addEventListener("mixer", e => { const m = JSON.parse(e.data); if (state) state.mixer = m; for (const l of live.values()) l.mixer?.(m); });
es.addEventListener("osrs", e => osrsNews(JSON.parse(e.data)));
es.addEventListener("wallpaper", e => { if (state) state.wallpaper = JSON.parse(e.data); $("#settings").open ? previewWall() : backdrop(); });
es.addEventListener("closing", () => { for (const f of document.querySelectorAll("iframe")) f.remove(); });
es.addEventListener("media", e => media(JSON.parse(e.data)));
let rev = 0;
es.addEventListener("layout", e => { layout = JSON.parse(e.data); layout.rev = ++rev; render(); });
es.addEventListener("state", e => {
  const st = JSON.parse(e.data), first = !state, fresh = !state || st.time > state.time; state = st;
  if (fresh) for (const k in st.metrics) { const h = hist[k] ??= []; if (!h.length || h[h.length - 1].t < st.time) h.push({ t: st.time, v: st.metrics[k] }); if (h.length > 300) h.shift(); }
  if (first) backdrop();
  bound(st.bound); setupNote(st.setup); osrsButton();
  if (fresh) { media(st.media); offerUpdate(st.update); }
  set($("#mode"), st.gaming ? "Game mode: updating every " + st.interval + " s" : "");
  if (!document.hidden && !dragging) { for (const l of live.values()) if (!resting(l.panel)) l.update(st); drawHeads(); }
});
es.onerror = () => set($("#mode"), "Not connected. Reopen Command Center if this stays.");
document.addEventListener("visibilitychange", () => { if (!document.hidden) render(); });
