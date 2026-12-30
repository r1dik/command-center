"use strict";
// The wheel on the Old School RuneScape panel. The server draws the category; the wheel then turns to it,
// so what the pointer shows is always what was drawn. The pointer is on the right, where the names read
// level. Turning is left to the graphics card, and nothing runs while the wheel stands still.
// Loaded before app.js, which calls in here.
const wheels = { spin: {}, at: {} }; // for each account: the spin that's going on, and the angle it rests at
const SPIN_MS = 4800;

const wheelUnder = (at, n) => ((Math.round(-at * n / 360) % n) + n) % n; // which category the pointer is on
function wheelAt(name, w) {
  const n = w.categories.length, on = w.offer?.category || w.wanted, at = wheels.at[name];
  if (at != null && (!on || w.categories[wheelUnder(at, n)] === on)) return at;
  return -Math.max(0, w.categories.indexOf(on || w.active?.group)) * 360 / n; // after a restart
}
const wheelRedraw = () => { for (const l of live.values()) l.osrs?.(); };

async function wheelSpin(name, w) {
  if (wheels.spin[name] || w.offer) return;
  const s = wheels.spin[name] = { cats: w.categories.join("\n"), from: wheelAt(name, w) }; wheelRedraw();
  try {
    const { category } = await post("/api/osrs/wheel/spin", { account: name }), n = w.categories.length;
    const places = w.categories.flatMap((c, i) => c === category ? [i] : []);
    if (wheels.spin[name] === s && places.length) {
      const i = places[Math.floor(Math.random() * places.length)], off = (Math.random() - .5) * Math.min(.6, n / 12); // not always the exact middle
      const turn = ((-(i + off) * 360 / n - s.from) % 360 + 360) % 360; s.to = s.from + 4 * 360 + turn; wheels.at[name] = s.to % 360;
      if (!matchMedia("(prefers-reduced-motion:reduce)").matches) { s.start = performance.now(); wheelRedraw(); await new Promise(r => setTimeout(r, SPIN_MS)); }
    }
  } catch (e) { toast(e.message); }
  if (wheels.spin[name] === s) delete wheels.spin[name];
  wheelRedraw();
  for (const n of document.querySelectorAll(".drawn")) { // in a small panel the answer can be below the edge
    const box = n.closest(".cols"); if (n.dataset.of !== name || !box) continue;
    const a = n.getBoundingClientRect(), b = box.getBoundingClientRect(), low = Math.min(a.bottom - b.bottom, a.top - b.top); if (low > 0) box.scrollTop += low / (n.currentCSSZoom || 1);
  }
}
// The spin to show now, if there is one. Other categories in the meantime end it.
function wheelNow(name, w) { const s = wheels.spin[name]; if (s && s.cats !== w.categories.join("\n")) { delete wheels.spin[name]; delete wheels.at[name]; return; } return s; }

function wheelDraw(name, w, says) {
  const cats = w.categories, n = cats.length, step = 360 / n, s = wheelNow(name, w), at = s?.start ? s.to : s ? s.from : wheelAt(name, w), hit = !s && (w.offer?.category || w.wanted) ? wheelUnder(at, n) : -1;
  const box = el("div", "wheel"), disc = el("div", "disc" + (n > 9 ? " many" : "")), face = svg("svg", { viewBox: "-100 -100 200 200", role: "img", "aria-label": "Wheel with " + cats.join(", ") }), pin = el("i", "pin"), hub = el("button", "hub", "Spin");
  const on = (deg, r) => `${(r * Math.cos(deg * Math.PI / 180)).toFixed(2)} ${(r * Math.sin(deg * Math.PI / 180)).toFixed(2)}`;
  cats.forEach((c, i) => {
    const a = (i - .5) * step, k = i === hit ? "on" : n % 2 && i === n - 1 ? "c" : i % 2 ? "b" : "a", t = el("span", i === hit ? "on" : "", c); t.style.setProperty("--turn", i * step + "deg"); t.setAttribute("aria-hidden", "true");
    face.append(svg("path", { class: k, d: `M0 0L${on(a, 97)}A97 97 0 0 1 ${on(a + step, 97)}Z` })); disc.append(t);
  });
  cats.forEach((c, i) => { const [cx, cy] = on((i - .5) * step, 93).split(" "); face.append(svg("circle", { class: "peg", cx, cy, r: 1.8 })); });
  disc.prepend(face); disc.style.transform = `rotate(${at}deg)`;
  hub.dataset.k = name + "/wheel/spin"; if (s || w.offer) hub.setAttribute("aria-disabled", "true"); if (w.offer && !s) hub.title = "Accept or veto this one first"; hub.onclick = () => wheelSpin(name, w);
  box.append(disc, pin, hub);
  if (s?.start) { // drawn again in the middle of a spin, it carries on where it was
    const go = disc.animate([{ transform: `rotate(${s.from}deg)` }, { transform: `rotate(${s.to}deg)` }], { duration: SPIN_MS, easing: "cubic-bezier(.15,.6,.12,1)", fill: "both" }); go.startTime = s.start;
    const near = Math.min(7, step * .18), tick = () => {
      if (!disc.isConnected || wheels.spin[name] !== s) return;
      const now = s.from + (s.to - s.from) * (go.effect.getComputedTiming().progress ?? 1), past = ((now / step + .5) % 1 + 1) % 1 * step; // since the last peg
      set(says, cats[wheelUnder(now, n)]); pin.style.transform = `rotate(${-18 * Math.max(0, 1 - (step - past) / near)}deg)`; requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick); says.textContent = cats[wheelUnder(s.from, n)];
  }
  return box;
}

function osrsWheel(a) {
  const w = a.wheel; if (!w) return;
  const spin = wheelNow(a.name, w), o = spin ? null : w.offer; // what was drawn stays a secret until the wheel stops
  const s = osrsSection("Current task", w.active?.group), act = (label, what, cls) => { const b = el("button", cls, label); b.disabled = !!spin; b.dataset.k = a.name + "/wheel/" + what; b.onclick = attempt(async () => { b.disabled = true; try { await post("/api/osrs/wheel/" + what, { account: a.name }); } finally { b.disabled = false; } }); return b; };
  if (w.active) {
    s.append(el("b", "task", w.active.title)); if (w.active.note) s.append(el("p", "hint", w.active.note));
    (w.active.parts || []).forEach((p, i) => s.append(osrsCheck(a, "wheel", i, p)));
  } else s.append(el("p", "hint", "Nothing yet. Spin the wheel."));
  const row = el("div", "acts-row"), says = el("p", "offer"), drawn = el("div", "drawn"), both = el("div", "spin"); drawn.dataset.of = a.name; says.tabIndex = -1; drawn.append(says);
  if (o) {
    says.textContent = o.title ? `${o.category}: ${o.title}` : `${o.category}: no task waiting. Accept, and Claude writes one the next time you ask.`;
    if (o.title && o.note) drawn.append(el("p", "hint", o.note));
    if (o.title && w.active) drawn.append(el("p", "hint", `Accepting puts ${w.active.title} back in the pool.`));
    row.append(act("Accept", "accept", "primary"), act("Veto", "veto"));
  } else {
    if (w.wanted && !spin) says.textContent = `Waiting for a task in ${w.wanted}. Ask Claude for it.`;
    if (w.wanted) row.append(act("Cancel", "veto")); if (w.active) row.append(act("Finish task", "finish"));
  }
  drawn.append(row); both.append(wheelDraw(a.name, w, says), drawn); s.append(both);
  if (w.pool?.length) s.append(osrsFold(a.name + "//pool", [el("span", "dim", `${w.pool.length} waiting in the pool`)], () => { const box = el("div", "parts"); for (const c of w.pool) { const r = el("div", "tick"); r.append(el("span", "", c.title), el("small", "", c.category)); box.append(r); } return box; }));
  return s;
}
