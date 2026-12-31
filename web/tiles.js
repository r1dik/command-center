"use strict";
// Tiles that stand in for a few panels. A folded tile shows the numbers that matter; pressing it opens
// its panels over everything but the music player. The panels themselves are the ordinary ones: they
// only live in the tile's own layer, and rest while it's closed. Loaded before app.js, which calls in here.
const pop = { open: "", layers: new Map() };
const folded = () => layout.panels.filter(p => p.type === "tile" && !p.in);
const inTile = id => layout.panels.filter(p => p.in === id);
// Panels in a closed tile aren't drawn, so they cost nothing.
const resting = p => !!p.in && p.in !== pop.open;

// ---- what a tile says ----
function tileFacts(p, st) {
  const m = st.metrics, all = inTile(p.id), has = t => all.some(q => q.type === t), keys = [...new Set(all.flatMap(q => q.metrics || []))], some = x => keys.some(k => k.startsWith(x));
  const pc = some("gpu.") || some("cpu.") || some("ram."), nums = [], bad = [], good = [];
  const num = (name, main, side) => { if (m[main] != null) nums.push([name, fmt(m[main]) + info(main)[1], side && m[side] != null ? fmt(m[side]) + " " + info(side)[1] : ""]); };
  if (some("gpu.")) num("Graphics card", "gpu.usage", "gpu.temp");
  if (some("cpu.")) num("Processor", "cpu.usage", "cpu.temp");
  if (some("ram.")) num("Memory", "ram.pct");
  if (some("server.")) { num(pc ? "Server load" : "CPU load", "server.cpu"); num(pc ? "Server memory" : "Memory", "server.ram_pct"); }
  const drives = Object.keys(m).filter(k => k.startsWith("disk.") && keys.some(q => q === k || q.endsWith("*") && k.startsWith(q.slice(0, -1)))).sort((a, b) => m[b] - m[a]);
  for (const k of drives) if (m[k] >= 85) bad.push(`Drive ${k[5].toUpperCase()} is ${m[k] >= 95 ? "almost full" : "filling up"}`);
  if (drives.length && !bad.length) good.push("Drives have room");
  let server = false;
  if (has("services")) { for (const s of st.services || []) if (!s.up) bad.push(`${s.name} is down`); if (st.services?.length) { server = true; good.push(count(st.services.length, "service")); } }
  if (has("containers") || has("amp")) {
    if (st.agent !== "off" && st.agent !== "ok") bad.push((st.agent[0].toUpperCase() + st.agent.slice(1)).split(". ")[0]);
    if (has("containers")) { for (const c of st.containers || []) if (c.state !== "running" && !(has("services") && (st.services || []).some(s => !s.up && s.name.toLowerCase() === c.name.toLowerCase()))) bad.push(`${c.name} isn't running`); if (st.containers?.length) { server = true; good.push(count(st.containers.length, "container")); } }
    if (has("amp")) {
      for (const s of st.servers || []) if (s.state === "failed") bad.push(`${s.name} has failed`);
      const on = (st.servers || []).filter(s => s.state === "up"), n = on.reduce((a, s) => a + (s.players || 0), 0); if (on.length) good.push(count(on.length, "game server") + " on" + (n ? ` with ${count(n, "player")}` : ""));
    }
  }
  return { nums, bad, good: good.length ? (server ? "All up: " : "") + good.join(", ") : nums.length ? "" : count(all.length, "panel") };
}
const count = (n, what) => `${n} ${what}${n === 1 ? "" : "s"}`;
const short = bad => bad.length > 2 ? `${bad.slice(0, 2).join(", ")} and ${bad.length - 2} more` : bad.join(", ");

function makeTile(p, body) {
  const face = el("button", "face"), nums = el("span", "tile-nums"), line = el("span", "tile-line"); face.append(nums, line); body.append(face);
  const corner = svg("svg", { viewBox: "0 0 16 16", class: "corner", "aria-hidden": "true" }); corner.append(svg("path", { d: "M9.5 2.5h4v4M13.5 2.5L9 7M6.5 13.5h-4v-4M2.5 13.5L7 9" })); face.append(corner);
  face.onclick = () => openTile(p.id); let was = "";
  return st => {
    const f = tileFacts(p, st), key = JSON.stringify(f); if (key === was) return; was = key;
    if (nums.children.length !== f.nums.length) nums.replaceChildren(...f.nums.map(() => { const n = el("span"); n.append(el("small"), el("b"), el("i")); return n; }));
    f.nums.forEach((x, i) => x.forEach((t, k) => set(nums.children[i].children[k], t)));
    const alarm = f.bad.length > 0, text = alarm ? short(f.bad) : f.good; body.parentNode?.classList.toggle("alarm", alarm); line.hidden = !text;
    line.replaceChildren(...alarm ? [warnMark(""), text] : f.good.startsWith("All up") ? [mark(true), text] : [text]); line.title = alarm ? f.bad.join("\n") : "";
    face.setAttribute("aria-label", `Open ${p.title}. ` + [...f.nums.map(x => x.filter(Boolean).join(" ")), text].join(". "));
  };
}

// ---- opening ----
// The largest room beside the music player. If it leaves too little, the panels take the whole
// dashboard and the player moves to the bar at the top, as it does for a game page.
function roomFor() {
  const m = innerWidth > 1100 && layout.panels.find(p => p.type === "media" && p.row <= 12), all = { col: 1, row: 1, w: 24, h: 12 }; if (!m) return { ...all, whole: true };
  const best = [{ ...all, h: m.row - 1 }, { ...all, row: m.row + m.h, h: 13 - m.row - m.h }, { ...all, w: m.col - 1 }, { ...all, col: m.col + m.w, w: 25 - m.col - m.w }].filter(r => r.w >= 11 && r.h >= 5).sort((a, b) => b.w * b.h - a.w * a.h)[0];
  return best && best.w * best.h >= 110 ? best : { ...all, whole: true };
}
function placeRoom() {
  const g = $("#grid"), bar = g.offsetWidth - g.clientWidth; // a scrollbar's room stays, so the player doesn't shift
  const on = !!pop.open, r = on && roomFor(), layer = on && pop.layers.get(pop.open); document.body.classList.toggle("pop-open", on); document.body.classList.toggle("pop-whole", on && !!r.whole);
  if (!on) g.style.scrollbarGutter = ""; else if (bar) g.style.scrollbarGutter = "stable";
  if (on) { put(layer.room, r); layer.layer.style.paddingRight = 20 + bar + "px"; }
  for (const p of layout.panels) if (!p.in) live.get(p.id)?.node.classList.toggle("under", on && (p.row > 12 || hit(p, r))); // nothing shines through
  aroundPanels();
}
function openTile(id, focus = true) {
  const was = pop.open; if (id && !pop.layers.has(id) || id && document.body.classList.contains("game-open") && !arranging) id = ""; if (id === was) return;
  if (id) { showOSRS(false); $("#grid").scrollTop = 0; } pop.open = id;
  for (const [k, l] of pop.layers) l.layer.hidden = k !== id;
  placeRoom(); if (!id) $("#tip").hidden = true;
  if (id) { if (state) for (const p of inTile(id)) live.get(p.id)?.update(state); drawHeads(); if (focus) $("[aria-expanded=true]", pop.layers.get(id).heads)?.focus(); }
  else if (focus && was) $(".face", live.get(was)?.node)?.focus();
}
// One layer for each folded tile, with the other tiles' names on top to change over.
function tileLayers() {
  const tiles = folded(), ids = tiles.map(p => p.id);
  for (const [id, l] of pop.layers) if (!ids.includes(id)) { l.layer.remove(); pop.layers.delete(id); if (pop.open === id) pop.open = ""; }
  for (const p of tiles) {
    let l = pop.layers.get(p.id);
    if (!l) {
      const layer = el("section", "pop"), room = el("div", "room"), top = el("div", "pop-top"), heads = el("div", "heads"), back = el("button", "back", "Put back on the dashboard"), x = icon("M4 4l8 8M12 4l-8 8", "Close", "pop-x"), inner = el("div", "inner");
      x.title = "Close (Esc)"; x.onclick = () => openTile(""); back.onclick = attempt(() => unfold(p.id)); back.title = "Unfold this tile, with everything where it was";
      top.append(heads, back, x); room.append(top, inner); layer.append(room); layer.hidden = true; $("#stage").append(layer); l = { layer, room, heads, inner }; pop.layers.set(p.id, l);
    }
    l.layer.setAttribute("aria-label", p.title);
    const key = JSON.stringify(tiles.map(t => [t.id, t.title])); if (l.key === key) continue; l.key = key;
    l.heads.replaceChildren(...tiles.map(t => { const b = el("button", "", t.title), on = t.id === p.id; b.dataset.tile = t.id; b.setAttribute("aria-expanded", on); b.title = on ? "Close" : "Open " + t.title; b.onclick = () => openTile(on ? "" : t.id); return b; }));
  }
}
const homeOf = p => p.in ? pop.layers.get(p.in)?.inner ?? $("#grid") : $("#grid");
// Trouble in a tile still shows while another one covers it.
function drawHeads() {
  if (!pop.open || !state) return;
  for (const b of pop.layers.get(pop.open).heads.children) {
    const t = layout.panels.find(p => p.id === b.dataset.tile); if (!t) continue;
    const bad = tileFacts(t, state).bad, key = bad.join("\n"); if (b.dataset.bad === key) continue; b.dataset.bad = key;
    b.classList.toggle("alarm", bad.length > 0); b.replaceChildren(t.title, ...bad.length ? [warnMark(short(bad))] : []);
  }
}
const unfold = id => { const t = layout.tiles.find(t => t.id === id); return post("/api/tiles", [{ ...t, folded: false }]).then(() => toast(`${t.title} is unfolded. Fold it again under Settings, Tiles.`)); };
addEventListener("keydown", e => {
  if (e.key !== "Escape" || !pop.open || $("#settings").open || !$("#slow").hidden || document.body.classList.contains("osrs-open")) return;
  openTile("");
});
addEventListener("resize", () => { if (pop.open) placeRoom(); });

// ---- the offer after the update, and Settings ----
function tileOffer() {
  const box = $("#tile-offer"), ts = (layout.tiles || []).filter(t => !t.folded); box.hidden = !layout.offerTiles || !ts.length; if (box.hidden || box.dataset.for === JSON.stringify(ts)) return; box.dataset.for = JSON.stringify(ts);
  const names = ts.map(t => t.title).join(" and "), yes = el("button", "primary", ts.length > 1 ? "Fold both" : "Fold it"), pick = el("button", "", "Choose panels"), no = el("button", "", "Not now"), text = el("p"), acts = el("div", "acts-row");
  text.append(el("b", "", `Fold ${names} into ${ts.length > 1 ? "tiles" : "a tile"}?`), " Press a tile and its panels open over everything but the music player. You can put them back any time.");
  yes.onclick = attempt(() => post("/api/tiles", ts.map(t => ({ ...t, folded: true })))); no.onclick = attempt(() => post("/api/tiles-seen")); pick.onclick = () => { openTab($("#tab-tiles")); $("#open-settings").click(); };
  acts.append(yes, pick, no); box.replaceChildren(text, acts);
}
const nameOf = p => p.title || { services: "Services", containers: "Containers", amp: "AMP servers", upnext: "Up next", clock: "Clock", note: "Note" }[p.type] || p.id;
function tileForm() {
  const can = layout.panels.filter(p => !["tile", "media", "mixer", "game", "osrs"].includes(p.type)), box = $("#tile-rows");
  box.replaceChildren(...layout.tiles.map(t => {
    const s = el("fieldset"), on = el("label", "check"), i = el("input"), list = el("div", "tile-panels"); s.dataset.tile = t.id; s.was = JSON.stringify([t.folded, [...t.panels].sort()]); i.type = "checkbox"; i.checked = t.folded; i.className = "fold"; on.append(i, " Fold into the tile ", el("b", "", t.title));
    list.append(...can.map(p => { const l = el("label", "check"), c = el("input"); c.type = "checkbox"; c.value = p.id; c.checked = t.panels.includes(p.id); c.onchange = () => { if (c.checked) for (const o of box.querySelectorAll(".tile-panels input")) if (o !== c && o.value === p.id) o.checked = false; }; l.append(c, " " + nameOf(p)); return l; }));
    s.append(on, list); return s;
  }));
  if (!layout.tiles.length) box.append(el("p", "hint", "There are no PC or server panels to fold."));
}
async function saveTiles() {
  const want = [...document.querySelectorAll("#tile-rows fieldset")].map(s => ({ s, id: s.dataset.tile, title: layout.tiles.find(t => t.id === s.dataset.tile)?.title || s.dataset.tile, folded: $(".fold", s).checked, panels: [...s.querySelectorAll(".tile-panels input:checked")].map(i => i.value) }))
    .filter(t => t.s.was !== JSON.stringify([t.folded, [...t.panels].sort()])).map(({ s, ...t }) => t);
  if (want.length) await post("/api/tiles", want);
}
