// Temporary: the demo dashboard in the real Edge.
import { spawn } from "node:child_process"; import fs from "node:fs"; import path from "node:path"; import os from "node:os";
const wait = ms => new Promise(r => setTimeout(r, ms)); let bad = 0;
const ok = (n, v, more = "") => { if (!v) bad++; console.log(v ? "ok  " : "FAIL", n, more); };
const drv = spawn(path.join(process.env.EDGEWEBDRIVER, "msedgedriver.exe"), ["--port=9515"]); await wait(2000);
const wd = async (m, p, b) => { const r = await fetch("http://127.0.0.1:9515" + p, { method: m, body: b && JSON.stringify(b) }), j = await r.json(); if (!r.ok) throw Error(JSON.stringify(j).slice(0, 600)); return j.value; };
const P = (id, type, title, col, row, w, h, metrics) => ({ id, type, title, col, row, w, h, ...(metrics && { metrics }) });
const full = [P("gpu", "stat", "Graphics card", 9, 10, 3, 3, ["gpu.temp", "gpu.usage", "gpu.power", "gpu.fan"]), P("cpu", "stat", "Processor", 5, 10, 4, 3, ["cpu.usage", "cpu.temp"]), P("gpu-power", "chart", "Graphics card power", 12, 10, 4, 3, ["gpu.power"]), P("memory", "meters", "Memory and storage", 1, 1, 4, 6, ["ram.pct", "gpu.vram_pct", "disk.*"]),
  P("services", "services", "Server services", 23, 1, 2, 4), P("load", "chart", "Load", 1, 10, 4, 3, ["gpu.usage", "cpu.usage"]), P("games", "game", "Games and AMP", 16, 10, 4, 3), P("server", "meters", "Server", 1, 7, 4, 3, ["server.cpu", "server.ram_pct"]), P("amp", "amp", "AMP servers", 20, 1, 3, 4), P("containers", "containers", "Containers", 20, 5, 5, 8),
  P("now-playing", "media", "", 5, 1, 15, 6), P("mixer", "mixer", "Volume", 5, 7, 7, 3), P("up-next", "upnext", "Up next", 12, 7, 8, 3), P("osrs", "osrs", "Old School RuneScape", 1, 13, 12, 8)];
async function run(name, f, setup) {
  console.log("== " + name);
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cc-")), start = () => spawn(path.resolve("new.exe"), ["demo"], { env: { ...process.env, COMMAND_CENTER_DIR: dir } }); let app = start(); await wait(1200);
  const file = path.join(dir, "config.json"), read = () => JSON.parse(fs.readFileSync(file)); app.kill(); await wait(400); const c = read(); c.games = [{ name: "Some game", exes: ["a.exe"], url: "https://example.com/" }]; setup(c); fs.writeFileSync(file, JSON.stringify(c)); app = start(); await wait(1200);
  const { sessionId } = await wd("POST", "/session", { capabilities: { alwaysMatch: { "ms:edgeOptions": { args: ["--headless=new", "--window-size=3440,1440", "--no-first-run"] } } } });
  const S = "/session/" + sessionId, js = (s, ...args) => wd("POST", S + "/execute/sync", { script: typeof s === "function" ? `return (${s})(...arguments)` : s, args });
  const el = async q => Object.values(await wd("POST", S + "/element", { using: "css selector", value: q }))[0];
  const T = { js, read, shot: async n => console.log(`PNG ${n} ` + await wd("GET", S + "/screenshot")), key: async k => { await wd("POST", S + "/actions", { actions: [{ type: "key", id: "k", actions: [{ type: "keyDown", value: k }, { type: "keyUp", value: k }] }] }); await wait(250); },
    click: async q => { await wd("POST", `${S}/element/${await el(q)}/click`, {}); await wait(450); }, size: async (width, height) => { await wd("POST", S + "/window/rect", { width, height }); await wait(600); },
    drag: async (q, dx, dy) => { const r = await js(q => { const r = document.querySelector(q).getBoundingClientRect(); return [r.left + 60, r.top + 60].map(Math.round); }, q); await wd("POST", S + "/actions", { actions: [{ type: "pointer", id: "m", parameters: { pointerType: "mouse" }, actions: [{ type: "pointerMove", duration: 0, x: r[0], y: r[1] }, { type: "pointerDown", button: 0 }, { type: "pointerMove", duration: 200, x: Math.round(r[0] + dx), y: Math.round(r[1] + dy) }, { type: "pointerUp", button: 0 }] }] }); await wait(600); },
    mouse: async (x, y, n = 1, gap = 60) => { const a = [{ type: "pointerMove", duration: 30, x: Math.round(x), y: Math.round(y) }]; for (let i = 0; i < n; i++) a.push(...(i ? [{ type: "pause", duration: gap }] : []), { type: "pointerDown", button: 0 }, { type: "pause", duration: 20 }, { type: "pointerUp", button: 0 }); await wd("POST", S + "/actions", { actions: [{ type: "pointer", id: "m", parameters: { pointerType: "mouse" }, actions: n ? a : a.slice(0, 1) }] }); await wait(500); },
    mcp: async (tool, args) => (await (await fetch(`http://127.0.0.1:${c.port}/mcp`, { method: "POST", headers: { Authorization: "Bearer " + c.mcpToken }, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: tool, arguments: args } }) })).json()).result };
  await wd("POST", S + "/url", { url: `http://127.0.0.1:${c.port}/login?k=${c.uiToken}` }); await wait(2500);
  await js(() => { window.errs = []; addEventListener("error", e => errs.push(e.message)); addEventListener("unhandledrejection", e => errs.push(String(e.reason))); });
  try { await f(T); } catch (e) { ok("run " + name, false, e.stack); }
  const errs = await js("return errs"); ok("no page errors", !errs.length, JSON.stringify(errs)); await wd("DELETE", S); app.kill(); await wait(300);
}
const spots = c => c.panels.filter(p => p.type !== "tile").map(p => [p.id, p.in || "", p.col, p.row, p.w, p.h].join()).sort().join(" ");
// Everything that shows: is anything over anything else, cut off, or over the player?
const look = T => T.js(() => {
  const out = [], vis = n => n.getClientRects().length && getComputedStyle(n).visibility === "visible", r = [...document.querySelectorAll(".panel,.pop-top")].filter(vis).map(n => [n.dataset.id || "top", n.getBoundingClientRect(), n]);
  for (let i = 0; i < r.length; i++) for (let k = 0; k < i; k++) { const a = r[i][1], b = r[k][1]; if (a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1) out.push(r[i][0] + " over " + r[k][0]); }
  for (const [n, b, node] of r) { if (b.left < 0 || b.right > innerWidth + 1) out.push(n + " off to the side"); if (pop.open && node.closest(".pop") && innerWidth > 1100 && b.bottom > innerHeight + 1) out.push(n + " below the screen"); }
  for (const f of document.querySelectorAll(".face")) if (vis(f)) for (const n of [...f.querySelectorAll("b,i,small,.tile-line")].filter(n => n.getClientRects().length)) { const a = n.getBoundingClientRect(), b = f.closest(".panel").getBoundingClientRect(); if (n.textContent && !n.closest("[hidden]") && (a.bottom > b.bottom + 1 || a.right > b.right + 1)) out.push(`tile text cut off: ${n.textContent}`); }
  return out;
});
const seen = (T, id) => T.js(id => { const n = document.querySelector(`[data-id="${id}"]`), r = n?.getBoundingClientRect(); return !!n && n.getClientRects().length > 0 && n.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)); }, id);
const fine = async (T, n) => { const x = await look(T); ok(n, !x.length, x.join("; ")); };
const pretty = T => T.js(() => { // made-up history and cover, for the pictures
  const c = document.createElement("canvas"), x = c.getContext("2d"); c.width = c.height = 600; const g = x.createLinearGradient(0, 0, 600, 600); g.addColorStop(0, "#d9822b"); g.addColorStop(.5, "#7b3f8c"); g.addColorStop(1, "#1f4f8f"); x.fillStyle = g; x.fillRect(0, 0, 600, 600); x.fillStyle = "#fff3"; for (let i = 0; i < 5; i++) { x.beginPath(); x.arc(300, 300, 60 + i * 45, 0, 7); x.lineWidth = 6; x.strokeStyle = "#ffffff30"; x.stroke(); }
  const u = c.toDataURL(); for (const i of document.querySelectorAll(".cover img,#art")) { i.dataset.id = "demo"; i.src = u; }
  for (const k in state.metrics) { const v = state.metrics[k], now = state.time; hist[k] = Array.from({ length: 290 }, (_, i) => ({ t: now - (290 - i) * 2050, v: Math.max(0, v * (1 + .08 * Math.sin(i / 9) + .05 * Math.sin(i / 2.3) + (i > 120 && i < 140 ? -.35 : 0))) })); }
});
const calm = T => T.js(() => { const f = tileFacts; tileFacts = (p, st) => f(p, { ...st, metrics: { ...st.metrics, "disk.h": 64, "disk.i": 58 }, services: st.services.map(s => ({ ...s, up: true })), containers: st.containers.map(c => ({ ...c, state: "running" })) }); for (const l of live.values()) l.update(state); });
const paper = T => T.js(() => { document.body.classList.add("wall"); document.documentElement.style.setProperty("--wall", "linear-gradient(120deg,#7a3b1c,#2d3a55 45%,#3f5a8a 70%,#223)"); });

const isOpen = t => t.js(() => pop.open), arrows = (t, id) => t.js(id => { const r = document.querySelector(`[data-id="${id}"] .corner`).getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; }, id);
// Clicks on the arrows, then again without moving the mouse.
async function sameSpot(t, id, where) {
  const [x, y] = await arrows(t, id); await t.mouse(x, y); ok(`${where}: ${id} opens`, await isOpen(t) === id); await fine(t, `${where}: ${id} open, all fits`); const hidden = await t.js(id => document.querySelector(`[data-id="${id}"]`).classList.contains("under"), id);
  ok(`${where}: arrows point in under the mouse`, await t.js((x, y) => { const n = document.elementFromPoint(x, y); return !!(n.closest(".shrink") || n.closest(".opened")); }, x, y), hidden ? "(over the panels)" : "(the tile itself)"); await t.shot(`${where}-${id}`);
  await t.mouse(x, y); ok(`${where}: the second click shrinks it`, await isOpen(t) === ""); await t.mouse(x, y, 2); ok(`${where}: a double click opens it and leaves it open`, await isOpen(t) === id);
  await t.mouse(x, y, 2); ok(`${where}: a double click shrinks it and leaves it shut`, await isOpen(t) === "");
  await t.mouse(x, y); await t.mouse(x - 300, y + 120, 0); ok(`${where}: once the mouse leaves, nothing to press is covered`, await t.js(() => { const s = document.querySelector(".shrink"); if (!s || s.hidden) return true; const b = s.getBoundingClientRect(); return ![...document.querySelectorAll(".pop:not([hidden]) :is(button,input,li button)")].some(n => { const r = n.getBoundingClientRect(); return r.width && r.left < b.right && b.left < r.right && r.top < b.bottom && b.top < r.bottom; }); }), await t.js(() => document.querySelector(".shrink")?.hidden ? "button gone" : "button stays"));
  await t.click(".pop:not([hidden]) .pop-x"); ok(`${where}: the button at the top right shrinks it`, await isOpen(t) === "");
  await t.key("\uE007"); ok(`${where}: Enter opens`, await isOpen(t) === id); await t.key("\uE007"); ok(`${where}: Enter again shrinks`, await isOpen(t) === ""); await t.key("\uE007"); await t.key("\uE00C"); ok(`${where}: Esc shrinks`, await isOpen(t) === "" && await t.js(id => document.activeElement === document.querySelector(`[data-id="${id}"] .face`), id));
}
const fold = t => t.js(() => post("/api/tiles", layout.tiles.map(x => ({ ...x, folded: true })))).then(() => wait(500));
const small = P("games", "game", "Games and AMP", 1, 5, 7, 2);
if (process.argv[2] === "shrink") {
  // tiles at the top left, the player in the middle: the panels open below and the tiles stay in sight
  await run("tiles in sight", async t => {
    await fold(t); await t.mcp("undo", {}); const at = { "pc-tile": [1, 1, 7, 2], "server-tile": [1, 3, 7, 2], games: [1, 5, 7, 2], "now-playing": [8, 1, 9, 6], "up-next": [17, 1, 8, 3], mixer: [17, 4, 8, 3], osrs: [1, 7, 24, 6] };
    await fold(t); await t.js(at => post("/api/layout", Object.entries(at).map(([id, [col, row, w, h]]) => ({ id, col, row, w, h }))), at); await wait(500); await paper(t); await pretty(t); await calm(t); await t.shot("insight-folded");
    for (const id of ["pc-tile", "server-tile"]) await sameSpot(t, id, "insight");
    const a = await arrows(t, "pc-tile"), b = await arrows(t, "server-tile"); await t.mouse(...a); await t.mouse(...b); ok("the other tile's arrows change over", await isOpen(t) === "server-tile"); await t.mouse(...b); ok("and shrink", await isOpen(t) === "");
    await t.js(() => { document.querySelector("[data-id=server-tile] .face").click(); document.querySelector("#arrange").click(); }); ok("no button in the way of Arrange", await t.js(() => { const s = document.querySelector(".shrink"); return !s || !s.getClientRects().length; })); await t.click("#arrange"); await t.key("\uE00C");
    for (const [x, y] of [[2560, 1080], [1920, 1080]]) { await t.size(x, y); await sameSpot(t, "pc-tile", "insight" + x); }
  }, c => { c.panels = full; });
  await run("covered, player on top", async t => { await t.click("#tile-offer .primary"); for (const id of ["pc-tile", "server-tile"]) await sameSpot(t, id, "covered"); }, c => { c.panels = full; });
  await run("covered, no large player", async t => { await t.click("#tile-offer .primary"); for (const id of ["pc-tile", "server-tile"]) await sameSpot(t, id, "whole"); await t.size(900, 800); await t.click("[data-id=pc-tile] .face"); ok("narrow: only the button on top", await t.js(() => document.querySelector(".shrink").hidden)); await t.click(".pop:not([hidden]) .pop-x"); ok("narrow: it shrinks", await isOpen(t) === ""); }, () => { });
  await run("covered, player on the left", async t => { await t.click("#tile-offer .primary"); console.log(JSON.stringify(t.read().panels.filter(p => !p.in).map(p => [p.id, p.col, p.row, p.w, p.h]))); for (const id of ["pc-tile", "server-tile"]) await sameSpot(t, id, "left"); }, c => { c.panels = [...full.filter(p => !["now-playing", "mixer", "up-next", "osrs", "load"].includes(p.id)).map(p => ({ ...p, col: p.id === "memory" || p.id === "server" ? 9 : p.id === "cpu" ? 13 : p.id === "gpu" ? 9 : p.id === "gpu-power" ? 17 : p.id === "games" ? 21 : p.col, row: ["cpu", "gpu", "gpu-power", "games"].includes(p.id) ? 13 : p.row, w: p.id === "games" ? 4 : p.w })), P("now-playing", "media", "", 1, 1, 8, 12)]; });
} else {
await run("full dashboard", async t => {
  const before = spots(t.read()); ok("offered once, nothing moved", await t.js(() => !document.querySelector("#tile-offer").hidden && !document.querySelector(".is-tile"))); await t.shot("1-offer");
  await t.click("#tile-offer .primary"); await wait(400);
  ok("both folded", await t.js(() => document.querySelectorAll(".is-tile").length === 2 && document.querySelector("#tile-offer").hidden)); await fine(t, "folded: all fits"); console.log(await t.js(() => [...document.querySelectorAll(".face")].map(f => f.getAttribute("aria-label")).join("\n")));
  await t.shot("2-folded-alarm"); await paper(t); await t.js(() => { window.wasFacts = tileFacts; }); await pretty(t); await calm(t); await wait(400); await t.shot("3-folded"); await t.js(() => { tileFacts = wasFacts; });
  // closed tiles cost nothing
  ok("panels in a closed tile rest", await t.js(async () => { let n = 0; const o = new MutationObserver(m => n += m.length); for (const l of document.querySelectorAll(".inner")) o.observe(l, { subtree: true, childList: true, characterData: true, attributes: true }); await new Promise(r => setTimeout(r, 4500)); o.disconnect(); return n; }) === 0);
  const playerWas = await t.js(() => document.querySelector("[data-id=now-playing]").getBoundingClientRect().width);
  await t.click("[data-id=pc-tile] .face"); await wait(300); const top = await t.js(() => document.querySelector("[data-id=now-playing]").getBoundingClientRect().width); ok("the player keeps its size", top === playerWas, `${playerWas} ${top}`); ok("nothing from further down shows", await t.js(() => getComputedStyle(document.querySelector("[data-id=osrs]")).visibility === "hidden")); await t.shot("4-pc-open"); await fine(t, "PC open: all fits");
  for (const id of ["cpu", "gpu", "gpu-power", "memory", "load", "now-playing"]) ok(id + " shows", await seen(t, id)); for (const id of ["mixer", "up-next", "games", "pc-tile"]) ok(id + " is covered", !await seen(t, id));
  ok("charts are drawn", await t.js(() => document.querySelector("[data-id=load] .line").getAttribute("d").length > 10));
  ok("the player works", await t.js(() => { const b = document.querySelector("[data-id=now-playing] .main"), r = b.getBoundingClientRect(); return b.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)); }));
  ok("trouble on the server shows here too", await t.js(() => /Homepage is down/.test(document.querySelector(".pop:not([hidden]) .heads .alarm[data-tile=server-tile]")?.textContent)));
  await t.key("\uE00C"); ok("Esc closes it and goes back to the tile", await t.js(() => !pop.open && document.activeElement === document.querySelector("[data-id=pc-tile] .face")));
  await t.key("\uE007"); ok("Enter opens it", await t.js(() => pop.open === "pc-tile")); ok("the head has the focus", await t.js(() => document.activeElement.dataset.tile === "pc-tile"));
  await t.click(".pop:not([hidden]) [data-tile=server-tile]"); await wait(200); await t.shot("5-server-open"); await fine(t, "server open: all fits"); ok("one at a time", await t.js(() => document.querySelectorAll(".pop:not([hidden])").length === 1)); for (const id of ["services", "server", "amp", "containers"]) ok(id + " shows", await seen(t, id)); ok("no scrollbars inside", await t.js(() => [...document.querySelectorAll(".pop:not([hidden]) ul,.pop:not([hidden]) .meters")].every(n => n.scrollHeight <= n.clientHeight + 1)));
  await t.click(".pop:not([hidden]) [data-tile=server-tile]"); ok("another click closes it", await t.js(() => !pop.open));
  // arrange inside a tile
  await t.click("[data-id=server-tile] .face"); await t.click("#arrange"); let a = t.read(); const w = await t.js(() => document.querySelector(".pop:not([hidden]) .inner").clientWidth / 24); await t.drag("[data-id=amp]", 0, 0); const amp = a.panels.find(p => p.id === "amp");
  await t.js(() => { const i = document.querySelector("[data-id=containers] .tools i").getBoundingClientRect(); window.grip = [i.left + 8, i.top + 8]; }); await t.shot("6-arrange-inside");
  await t.js(async w => { const n = document.querySelector("[data-id=containers]"), g = n.querySelector(".tools i"), [x, y] = grip, e = (k, x, y) => new PointerEvent(k, { bubbles: true, pointerId: 1, clientX: x, clientY: y, button: 0 }); n.setPointerCapture = () => { }; g.dispatchEvent(e("pointerdown", x, y)); n.dispatchEvent(e("pointermove", x - 3 * w, y)); n.dispatchEvent(e("pointerup", x - 3 * w, y)); await new Promise(r => setTimeout(r, 500)); }, w);
  let b = t.read(); ok("a panel can be resized in an open tile", b.panels.find(p => p.id === "containers").w === a.panels.find(p => p.id === "containers").w - 3 && b.panels.find(p => p.id === "containers").in === "server-tile"); ok("dropping it in place changes nothing", JSON.stringify(b.panels.find(p => p.id === "amp")) === JSON.stringify(amp));
  await t.click("#arrange"); await t.click(".pop:not([hidden]) .pop-x");
  // arrange the folded dashboard, then see that the open one doesn't notice
  await t.click("#arrange"); await t.shot("7-arrange-folded"); a = t.read(); await t.drag("[data-id=games]", (await t.js(() => document.querySelector("#grid").clientWidth)) / 24 * -8, 0); await t.click("#arrange"); console.log("games", JSON.stringify(a.panels.find(p => p.id === "games")), JSON.stringify(t.read().panels.find(p => p.id === "games")));
  // other things that open large
  await t.click("[data-id=pc-tile] .face"); await t.click("#osrs"); await wait(200); ok("OSRS takes over", await t.js(() => !pop.open && document.body.classList.contains("osrs-open"))); await t.key("\uE00C"); ok("Esc closes only that", await t.js(() => !document.body.classList.contains("osrs-open")));
  await t.js(() => document.querySelector(".launch button").click()); await wait(1200); ok("a game page opens", await t.js(() => document.body.classList.contains("game-open"))); ok("no layer over it", await t.js(() => { const n = document.elementFromPoint(innerWidth / 2, innerHeight / 2); return n.tagName === "IFRAME"; })); await t.click("#volume"); ok("volume works there", await seen(t, "mixer")); await t.shot("8-game"); await t.click("#close-game"); await fine(t, "back from the game");
  await t.click("[data-id=pc-tile] .face"); await t.js(() => [...document.querySelectorAll(".launch button")][0].click()); await wait(800); ok("a game closes an open tile", await t.js(() => !pop.open && document.body.classList.contains("game-open"))); await t.click("#close-game");
  await t.click("#slow-open"); await t.js(() => document.querySelector("[data-id=pc-tile] .face").click()); await t.key("\uE00C"); ok("Esc closes the programs list first", await t.js(() => pop.open === "pc-tile" && document.querySelector("#slow").hidden)); await t.key("\uE00C"); ok("then the tile", await t.js(() => !pop.open));
  // sizes
  for (const [x, y] of [[2560, 1080], [1920, 1080], [1280, 720], [900, 800]]) { await t.size(x, y); await fine(t, `folded at ${x}`); await t.js(() => openTile("pc-tile")); await wait(200); await fine(t, `PC open at ${x}`); if (x !== 2560) await t.shot(`9-pc-${x}`); await t.js(() => openTile("")); if (x === 1920 || x === 900) await t.shot(`9-folded-${x}`); }
  await t.size(3440, 1440);
  // one back, then the other
  await t.click("[data-id=server-tile] .face"); await t.click(".pop:not([hidden]) .back"); await wait(400); ok("the server is back", await t.js(() => !pop.open && !!document.querySelector("#grid [data-id=containers]"))); await fine(t, "PC folded only"); await t.shot("10-pc-only");
  await t.click("#arrange"); await t.js(() => document.querySelector("[data-id=pc-tile] .tools button").click()); await wait(500); await t.click("#arrange"); ok("the open layout is as it was", spots(t.read()) === before, spots(t.read()) + "\n" + before); await fine(t, "open layout"); await t.shot("11-open-again");
  await t.click("#undo"); ok("Undo folds it again", await t.js(() => !!document.querySelector(".is-tile"))); await t.click("#undo"); await wait(200); ok("and again", await t.js(() => document.querySelectorAll(".is-tile").length === 2)); await fine(t, "after Undo");
  // Settings
  await t.click("#open-settings"); await wait(500); await t.click("#tab-tiles"); await t.shot("12-settings");
  await t.js(() => { const f = id => document.querySelector(`#tile-rows [data-tile=${id}]`); f("pc-tile").querySelector(".fold").click(); f("server-tile").querySelector("[value=load]").click(); }); ok("a panel is in one tile", await t.js(() => !document.querySelector("#tile-rows [data-tile=pc-tile] [value=load]").checked));
  await t.click("#save"); await wait(700); b = t.read(); console.log("saved", JSON.stringify(b.panels.filter(p => p.type === "tile").map(p => [p.id, p.in, p.panels]))); ok("load moved to the server tile", b.panels.find(p => p.id === "load").in === "server-tile" && !b.panels.find(p => p.id === "cpu").in); await fine(t, "after Settings"); await t.shot("13-after-settings");
  // Claude
  const r = await t.mcp("set_tile", { id: "pc-tile", folded: true }); ok("Claude can fold", !r.isError, r.content[0].text); await wait(500); await fine(t, "after Claude"); ok("and gets told no about the player", (await t.mcp("set_tile", { id: "x", title: "X", panels: ["now-playing"] })).isError);
}, c => { c.panels = full; });
await run("no player on the dashboard", async t => {
  await t.click("#tile-offer .primary"); await wait(400); await fine(t, "folded"); await t.shot("20-new-folded"); await t.click("[data-id=server-tile] .face"); ok("the small player stays", await t.js(() => { const b = document.querySelector("#toggle"), r = b.getBoundingClientRect(); return b.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)); })); await fine(t, "open"); await t.shot("21-new-server"); await t.click(".pop:not([hidden]) [data-tile=pc-tile]"); await t.shot("22-new-pc");
}, () => { });
await run("player in the middle", async t => {
  await t.click("#tile-offer button:last-child"); await wait(300); ok("not now", t.read().tilesSeen === true && await t.js(() => document.querySelector("#tile-offer").hidden)); await t.mcp("set_tile", { id: "pc-tile" }); await wait(400); await t.click("[data-id=pc-tile] .face"); ok("the whole dashboard, with the small player on top", await t.js(() => document.body.classList.contains("pop-whole") && document.querySelector("#media").getClientRects().length > 0)); await fine(t, "open"); await t.shot("23-middle");
}, c => { c.panels = [...full.filter(p => ["cpu", "gpu"].includes(p.id)), P("now-playing", "media", "", 7, 4, 12, 6)]; });
}
drv.kill(); console.log(bad ? bad + " failed" : "all fine"); process.exit(bad ? 1 : 0);
