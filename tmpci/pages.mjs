// Temporary: game pages in the real Edge, with stand-in games and stand-in pages.
import { spawn } from "node:child_process"; import fs from "node:fs"; import path from "node:path"; import os from "node:os"; import http from "node:http";
const wait = ms => new Promise(r => setTimeout(r, ms)); let bad = 0; const part = process.argv[2];
const ok = (n, v, more = "") => { if (!v) bad++; console.log(v ? "ok  " : "FAIL", n, more); };
const drv = spawn(path.join(process.env.EDGEWEBDRIVER, "msedgedriver.exe"), ["--port=9515"]); await wait(1500);
const wd = async (m, p, b) => { const r = await fetch("http://127.0.0.1:9515" + p, { method: m, body: b && JSON.stringify(b) }), j = await r.json(); if (!r.ok) throw Error(JSON.stringify(j).slice(0, 600)); return j.value; };
const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cc-"));
const serve = (port, t) => new Promise(r => { const s = http.createServer((q, a) => { a.setHeader("Content-Type", "text/html"); a.setHeader("Connection", "close"); a.end(`<body style="background:#24303a;color:#fff;font:40px sans-serif">${t}`); }).listen(port, "127.0.0.1", () => r(s)); });
await serve(9101, "Page one"); await serve(9102, "Page two");
for (const n of ["StandInOne", "StandInTwo"]) fs.copyFileSync(process.execPath, path.join(dir, n + ".exe"));
const procs = {}, play = n => procs[n] = spawn(path.join(dir, n + ".exe"), ["-e", "setInterval(()=>{},1000)"]), quit = n => { procs[n]?.kill(); delete procs[n]; };
const P = (id, type, title, col, row, w, h, metrics) => ({ id, type, title, col, row, w, h, ...(metrics && { metrics }) });
const start = () => spawn(path.resolve("new.exe"), ["serve"], { env: { ...process.env, COMMAND_CENTER_DIR: dir } });
let app = start(); await wait(1500); app.kill(); await wait(300);
const file = path.join(dir, "config.json"), c = JSON.parse(fs.readFileSync(file)); ok("older settings don't mention it", !("pagesByHand" in c));
c.panels = [P("games", "game", "Games", 1, 1, 9, 4), P("cpu", "stat", "Processor", 10, 1, 7, 4, ["cpu.usage"]), P("mixer", "mixer", "Volume", 17, 1, 8, 4), P("now-playing", "media", "", 1, 5, 10, 8), P("osrs", "osrs", "Old School RuneScape", 11, 5, 14, 8)];
c.games = [{ name: "One", exes: ["StandInOne.exe"], url: "http://127.0.0.1:9101/" }, { name: "Two", exes: ["StandInTwo.exe"], url: "http://127.0.0.1:9102/" }]; fs.writeFileSync(file, JSON.stringify(c)); app = start(); await wait(1500);
const { sessionId } = await wd("POST", "/session", { capabilities: { alwaysMatch: { "ms:edgeOptions": { args: ["--headless=new", "--window-size=3440,1440", "--no-first-run"] } } } });
const S = "/session/" + sessionId, js = (s, ...a) => wd("POST", S + "/execute/sync", { script: typeof s === "function" ? `return (${s})(...arguments)` : s, args: a });
const click = async q => { const e = Object.values(await wd("POST", S + "/element", { using: "css selector", value: q }))[0]; await wd("POST", `${S}/element/${e}/click`, {}); };
const shot = async n => console.log(`PNG ${n} ` + await wd("GET", S + "/screenshot")), size = async (width, height) => { await wd("POST", S + "/window/rect", { width, height }); await wait(400); };
const open = async () => { await wd("POST", S + "/url", { url: `http://127.0.0.1:${c.port}/login?k=${c.uiToken}` }); await wait(1500); await js(() => { window.errs = []; addEventListener("error", e => errs.push(e.message)); addEventListener("unhandledrejection", e => errs.push(String(e.reason))); }); };
const mcp = async (tool, a = {}) => (await (await fetch(`http://127.0.0.1:${c.port}/mcp`, { method: "POST", headers: { Authorization: "Bearer " + c.mcpToken }, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: tool, arguments: a } }) })).json()).result;
const see = () => js(() => ({ full: document.body.classList.contains("game-open"), page: document.querySelector("#game b")?.textContent, frame: document.querySelector(".is-game iframe")?.src, hint: document.querySelector(".launch .hint")?.textContent, on: state.games.filter(g => g.running).map(g => g.name).join(), ready: state.games.filter(g => g.ready).length, cpu: !!document.querySelector(".is-stat") && getComputedStyle(document.querySelector(".is-stat")).visibility, volume: getComputedStyle(document.querySelector("#volume")).display, close: getComputedStyle(document.querySelector("#close-game")).display }));
const until = async (n, f, ms = 20000) => { const t = Date.now(); let x; do { x = await see(); if (f(x)) break; await wait(250); } while (Date.now() - t < ms); ok(n, f(x), JSON.stringify(x)); return x; };
const running = async (names) => until(`programs seen: ${names || "none"}`, x => x.on === names);
const at = (n, x, want) => ok(n, want ? x.full && x.page === want && x.frame.endsWith(want === "One" ? "9101/" : "9102/") && x.cpu === "hidden" && x.close !== "none" : !x.full && !x.frame && x.cpu === "visible" && x.close === "none", JSON.stringify(x));
const button = n => js(n => { [...document.querySelectorAll(".launch button")].find(b => b.textContent === "Open " + n).click(); }, n);
const tick = async on => { await click("#open-settings"); await wait(700); await click("#tab-games"); const was = await js(() => F.openPages.checked); if (was !== on) await click("[name=openPages]"); await click("#save"); await wait(700); ok("saved", !(await js(() => $("#settings").open)), await js(() => $("#form-error").textContent)); return was; };
const saved = () => !!JSON.parse(fs.readFileSync(file)).pagesByHand;
try {
  await open(); await until("pages answer", x => x.ready === 2);
  if (part === "auto") { // as it always was
    ok("hint", (await see()).hint === "Game pages open by themselves when the game starts.");
    play("StandInOne"); await running("One"); at("it opens by itself", await see(), "One");
    play("StandInTwo"); await running("One,Two"); at("the next one takes over", await see(), "Two");
    quit("StandInTwo"); await running("One"); at("back to the first", await see(), "One");
    ok("ticked for an older setup", await tick(false)); at("switching it off leaves an open page", await see(), "One"); quit("StandInOne"); await running(""); at("which closes with its game", await see());
    play("StandInOne"); await running("One"); at("and doesn't come back", await see());
    ok("unticked now", !(await tick(true))); await wait(2500); at("switching it on waits for the next start", await see()); quit("StandInOne"); await running(""); play("StandInOne"); await running("One"); at("opens again", await see(), "One");
  }
  if (part === "hand") {
    ok("Claude can set it", !(await mcp("set_game_pages", { mode: "hand" })).isError && saved()); await wait(500); let x = await see(); ok("the hint says so at once", x.hint === "Game pages open only when you press a button."); ok("Claude can read it", (await mcp("get_status")).content[0].text.includes('"gamePages": "hand"'));
    play("StandInOne"); await running("One"); at("the dashboard stays", await see()); await wait(4500); at("and goes on staying", await see()); await open(); at("also after a refresh while it runs", await see());
    const note = (await mcp("get_status")).content[0].text; ok("the game still counts as running", /"name": "One"[^}]*"running": true/.test(note));
    await button("One"); await wait(400); at("the button opens it", await see(), "One"); ok("with the volume button", (await see()).volume !== "none"); await click("#volume"); ok("volume shows", await js(() => getComputedStyle(document.querySelector(".is-mixer")).visibility === "visible")); await click("#volume");
    await shot("open-by-hand"); play("StandInTwo"); await running("One,Two"); at("another game leaves it", await see(), "One"); quit("StandInOne"); await running("Two"); at("it stays when its game closes", await see(), "One"); quit("StandInTwo"); await running(""); at("and when the other does", await see(), "One");
    await click("#close-game"); await wait(300); at("Close page puts the dashboard back", await see());
    // a page whose own app closes and comes back; time is made up
    const feed = (ready, secs) => js((ready, secs) => { const st = structuredClone(state); st.time += secs * 1000; for (const g of st.games) { g.ready = ready; g.running = false; } live.get("games").update(st); return document.body.classList.contains("game-open"); }, ready, secs);
    await button("Two"); ok("open", await feed(true, 0)); ok("its app closes", !(await feed(false, 2))); ok("a hiccup brings it back", await feed(true, 10)); await feed(false, 20); await feed(false, 150); ok("long gone, it stays away", !(await feed(true, 160)));
  }
  if (part === "looks") {
    await mcp("set_game_pages", { mode: "hand" }); await wait(500); await shot("dashboard");
    const names = await js(async () => (await (await fetch("/api/settings")).json()).colorProfiles?.map(p => p.file || p.name || JSON.stringify(p))); console.log("profiles", JSON.stringify(names)?.slice(0, 300));
    if (names?.length) { console.log((await mcp("set_game_colors", { game: "One", profile: names[0], normal: names.at(-1) })).content[0].text); await wait(3000); const n = async () => /"colorNote": "([^"]*)"/.exec((await mcp("get_status")).content[0].text)?.[1]; const a = await n(); play("StandInOne"); await running("One"); await wait(6000); const b = await n(); quit("StandInOne"); console.log("color notes", a, "|", b); at("no page meanwhile", await see()); }
    for (const [w, h] of [[3440, 1440], [1920, 1080], [1280, 720], [600, 800]]) { await size(w, h); await click("#open-settings"); await wait(700); await click("#tab-games"); await wait(200); ok("unticked at " + w, await js(() => { const b = document.querySelector("[name=openPages]"); b.scrollIntoView({ block: "center" }); const p = $("#pages"); return !b.checked && p.scrollWidth <= p.clientWidth; })); await shot("settings-" + w); await js(() => $("#settings").close()); }
  }
  const errs = await js("return errs"); ok("no page errors", !errs.length, JSON.stringify(errs));
} catch (e) { ok("run", false, e.stack); }
for (const n of Object.keys(procs)) quit(n); await wd("DELETE", S).catch(() => { }); app.kill(); drv.kill(); console.log(bad ? `${bad} failed` : "all fine"); process.exit(bad ? 1 : 0);
