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

const his = [P("gpu", "stat", "Graphics card", 1, 7, 5, 3, ["gpu.temp", "gpu.usage", "gpu.power", "gpu.fan"]), P("cpu", "stat", "Processor", 6, 7, 4, 3, ["cpu.usage", "cpu.temp"]), P("memory", "meters", "Memory and storage", 10, 7, 4, 6, ["ram.pct", "gpu.vram_pct", "disk.*"]), P("load", "chart", "Load", 1, 10, 9, 3, ["gpu.usage", "cpu.usage"]),
  P("services", "services", "Server services", 14, 7, 3, 6), P("server", "meters", "Server", 17, 7, 3, 6, ["server.cpu", "server.ram_pct"]), P("containers", "containers", "Containers", 20, 7, 5, 6), P("games", "game", "Games and AMP", 1, 5, 7, 2), P("now-playing", "media", "", 8, 1, 9, 6), P("mixer", "mixer", "Volume", 17, 4, 8, 3), P("up-next", "upnext", "Up next", 17, 1, 8, 3), P("osrs", "osrs", "Old School RuneScape", 1, 13, 24, 6)];
const at = { "pc-tile": [1, 1, 7, 2], "server-tile": [1, 3, 7, 2], games: [1, 5, 7, 2], "now-playing": [8, 1, 9, 6], "up-next": [17, 1, 8, 3], mixer: [17, 4, 8, 3], osrs: [1, 7, 24, 6] };
async function hisLayout(t) { await t.js(() => post("/api/tiles", layout.tiles.map(x => ({ ...x, folded: true })))); await wait(500); await t.js(at => post("/api/layout", Object.entries(at).map(([id, [col, row, w, h]]) => ({ id, col, row, w, h }))), at); await wait(500); await paper(t); await pretty(t); await calm(t); }
await run("up next", async t => {
  await hisLayout(t); await fine(t, "all fits"); await t.shot("upnext");
  const c = await t.js(() => { const r = document.querySelector("button.card").getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; }); await t.mouse(...c, 0); await wait(300); ok("the play mark shows", await t.js(() => +getComputedStyle(document.querySelector("button.card .play-mark")).opacity > .9)); await t.shot("upnext-hover");
  await t.mouse(...c); ok("a press says what plays", await t.js(() => document.querySelector("#toast").textContent) === "Playing A show with new episodes, S2 E5 in your media app", await t.js(() => document.querySelector("#toast").textContent)); await t.shot("upnext-pressed"); ok("the line is back", await t.js(() => document.querySelector(".what-next span").textContent) === "S2 E5 and 1 more");
  ok("covers keep their shape", await t.js(() => [...document.querySelectorAll(".card .pic")].every(p => { const r = p.getBoundingClientRect(); return Math.abs(r.width / r.height - 2 / 3) < .03 && r.height > 100; })));
}, c => { c.panels = his; });
drv.kill(); process.exit(bad ? 1 : 0);
