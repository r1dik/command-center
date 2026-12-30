// Temporary: the wheel in the real Edge, with made-up accounts.
import { spawn } from "node:child_process"; import fs from "node:fs"; import path from "node:path"; import os from "node:os";
const wait = ms => new Promise(r => setTimeout(r, ms)); let bad = 0; const part = process.argv[2];
const ok = (n, v, more = "") => { if (!v) bad++; console.log(v ? "ok  " : "FAIL", n, more); };
const drv = spawn(path.join(process.env.EDGEWEBDRIVER, "msedgedriver.exe"), ["--port=9515"]); await wait(2000);
const wd = async (m, p, b) => { const r = await fetch("http://127.0.0.1:9515" + p, { method: m, body: b && JSON.stringify(b) }), j = await r.json(); if (!r.ok) throw Error(JSON.stringify(j).slice(0, 600)); return j.value; };
const P = (id, type, title, col, row, w, h, metrics) => ({ id, type, title, col, row, w, h, ...(metrics && { metrics }) });
const pool = cats => cats.flatMap((c, i) => i % 3 === 2 ? [] : [{ category: c, title: "A task in " + c, note: "Something to keep in mind", steps: [{ text: "First" }] }, { category: c, title: "Another one in " + c }]);
const six = ["Quests", "Skilling", "Bosses", "Money making", "Collection log", "Free choice"], twelve = ["Quests", "Skilling", "Bosses", "Money making", "Collection log hunting", "Free choice", "Minigames", "Achievement diaries", "Clue scrolls", "Supercalifragilistic things", "Slayer", "Farming"];
const accounts = [{ name: "Tester", goals: [{ id: "a", title: "A long quest", parts: [{ skill: "Magic", level: 75 }, { text: "By hand" }] }, { id: "b", title: "First big boss", parts: [{ text: "Gear" }, { text: "Practice" }] }], wishes: [], wheel: { categories: six, active: { category: "Quests", title: "Finish the island quests", note: "Bring food", steps: [{ text: "Talk to the sailor" }, { text: "Build the raft" }] }, pool: pool(six) } },
  { name: "Twelve", wheel: { categories: twelve, pool: pool(twelve) } }, { name: "Two", wheel: { categories: ["Heads", "Tails"], pool: pool(["Heads", "Tails"]) } }, { name: "Five", wheel: { categories: six.slice(0, 5), pool: pool(six.slice(0, 5)) } }];
const sample = name => JSON.stringify({ schemaVersion: "1.6.0", timestamp: Date.now(), rsn: name, combatLevel: 80, totalLevel: 1204, totalXp: 9000000, accountTypeName: "normal", knownAccountValueWithGeEstimate: 2000000, skills: { Magic: { level: 70, xp: 750000 }, Hitpoints: { level: 60, xp: 300000 } }, inventory: { loaded: true, items: [{ name: "Coins", quantity: 500000, price: 1 }] }, equipment: { loaded: true, items: [] }, bank: { loaded: true, lastSeenTimestamp: Date.now(), items: [] }, quests: { finished: 61, total: 170, entries: [{ name: "Cook's Assistant", state: "FINISHED" }] }, achievementDiaries: { regions: [{ name: "Varrock", easy: { complete: true, tasksCompleted: 14, tasksTotal: 14 }, medium: { tasksCompleted: 5, tasksTotal: 13 } }] } });
async function run(name, panel, args, f) {
  console.log("== " + name); const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cc-")), ex = path.join(dir, "exports"); fs.mkdirSync(ex); fs.writeFileSync(path.join(ex, "Tester.json"), sample("Tester"));
  const start = () => spawn(path.resolve("new.exe"), ["demo"], { env: { ...process.env, COMMAND_CENTER_DIR: dir } }); let app = start(); await wait(1200); app.kill(); await wait(400);
  const file = path.join(dir, "config.json"), c = JSON.parse(fs.readFileSync(file)); c.panels = [P("now-playing", "media", "", 13, 1, 12, 6), P("osrs", "osrs", "Old School RuneScape", ...panel)]; fs.writeFileSync(file, JSON.stringify(c)); fs.writeFileSync(path.join(dir, "osrs.json"), JSON.stringify({ folder: ex, accounts })); app = start(); await wait(1500);
  const { sessionId } = await wd("POST", "/session", { capabilities: { alwaysMatch: { "ms:edgeOptions": { args: ["--headless=new", "--window-size=3440,1440", "--no-first-run", ...(args.length ? args : ["--force-prefers-no-reduced-motion"])] } } } });
  const S = "/session/" + sessionId, js = (s, ...a) => wd("POST", S + "/execute/sync", { script: typeof s === "function" ? `return (${s})(...arguments)` : s, args: a });
  const T = { js, part: async (n, q) => { const e = Object.values(await wd("POST", S + "/element", { using: "css selector", value: q }))[0]; console.log(`PNG ${n} ` + await wd("GET", `${S}/element/${e}/screenshot`)); }, plan: () => JSON.parse(fs.readFileSync(path.join(dir, "osrs.json"))), shot: async n => console.log(`PNG ${n} ` + await wd("GET", S + "/screenshot")), key: async k => { await wd("POST", S + "/actions", { actions: [{ type: "key", id: "k", actions: [{ type: "keyDown", value: k }, { type: "keyUp", value: k }] }] }); },
    click: async q => { const e = Object.values(await wd("POST", S + "/element", { using: "css selector", value: q }))[0]; await wd("POST", `${S}/element/${e}/click`, {}); }, size: async (width, height) => { await wd("POST", S + "/window/rect", { width, height }); await wait(500); },
    open: async () => { await wd("POST", S + "/url", { url: `http://127.0.0.1:${c.port}/login?k=${c.uiToken}` }); await wait(1800); await js(() => { window.errs = []; addEventListener("error", e => errs.push(e.message)); addEventListener("unhandledrejection", e => errs.push(String(e.reason))); }); },
    mcp: async (tool, a) => (await (await fetch(`http://127.0.0.1:${c.port}/mcp`, { method: "POST", headers: { Authorization: "Bearer " + c.mcpToken }, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: tool, arguments: a } }) })).json()).result };
  await T.open(); await js(b => post("/api/osrs/import", b), { accounts }); await wait(600); await tab(T, "Tester"); await wait(200); try { await f(T); } catch (e) { ok("run " + name, false, e.stack); }
  const errs = await js("return errs"); ok("no page errors", !errs.length, JSON.stringify(errs)); await wd("DELETE", S); app.kill(); await wait(300);
}
const tab = (T, n) => T.js(n => { osrs.tab = n; wheelRedraw(); }, n);
// What's under the pointer's tip, by looking at the page itself.
const see = T => T.js(() => {
  const d = document.querySelector(".wheel"), p = document.querySelector(".pin").getBoundingClientRect(), b = d.getBoundingClientRect(), y = b.top + b.height / 2, hits = document.elementsFromPoint(b.right - b.width * .1, y), seg = hits.find(n => n.tagName === "path"), cats = osrs.now.accounts.find(a => a.name === osrs.tab).wheel.categories;
  const i = seg ? [...seg.parentNode.querySelectorAll("path")].indexOf(seg) : -1, t = document.querySelector(".disc span.on")?.getBoundingClientRect();
  return { cat: cats[i], lit: seg?.classList.contains("on"), level: t && Math.abs(t.top + t.height / 2 - y) / b.height, says: document.querySelector(".drawn .offer").textContent, offer: osrs.now.accounts.find(a => a.name === osrs.tab).wheel.offer?.category, accept: !!document.querySelector("[data-k$='/wheel/accept']"), going: !!wheels.spin[osrs.tab], pinRight: p.left > b.left + b.width / 2, m: new DOMMatrix(getComputedStyle(document.querySelector(".disc")).transform) && (() => { const m = new DOMMatrix(getComputedStyle(document.querySelector(".disc")).transform); return Math.atan2(m.b, m.a) * 180 / Math.PI; })() };
});
const landed = (n, x) => ok(n, x.cat && x.cat === x.offer && x.lit && x.accept && !x.going && x.says.startsWith(x.offer + ":") && x.level < .17, JSON.stringify(x));
if (part === "spin") await run("spins", [1, 1, 12, 12], [], async T => {
  ok("starts at rest", !(await see(T)).going); await T.shot("rest");
  await T.click(".hub"); await wait(250); let x = await see(T); ok("turning, and nothing given away", x.going && !x.accept && !x.lit && !x.says.includes(":"), JSON.stringify(x)); await T.click(".hub"); await wait(200); await T.click(".hub");
  const seen = []; for (let i = 0; i < 4; i++) { await wait(120); seen.push((await see(T)).m); } ok("it moves", new Set(seen.map(Math.round)).size > 2, seen.join()); await T.shot("turning");
  // another change arrives: the wheel goes on from where it was
  const jump = await T.js(async () => { const ang = () => { const d = document.querySelector(".disc"), s = wheels.spin.Tester; return s.from + (s.to - s.from) * d.getAnimations()[0].effect.getComputedTiming().progress; }; const node = document.querySelector(".disc"), a = ang(), t = performance.now(); await post("/api/osrs/tick", { account: "Tester", goal: "a", part: 1, done: true }); while (document.querySelector(".disc") === node && performance.now() - t < 1500) await new Promise(r => setTimeout(r, 5)); const b = ang(); return { redrawn: document.querySelector(".disc") !== node, a, b, ms: performance.now() - t }; });
  ok("drawn again in the middle, it goes on", jump.redrawn && jump.b >= jump.a && jump.b - jump.a < 1.7 * jump.ms, JSON.stringify(jump)); await wait(3900); x = await see(T); landed("lands on what was drawn", x); await T.shot("landed");
  ok("one spin only", T.plan().accounts[0].wheel.offer.category === x.offer); await T.click(".hub"); await wait(300); ok("Spin rests until it's answered", !(await see(T)).going);
  // refresh while an offer waits, then many spins at once on all wheels
  await T.open(); landed("after a refresh", await see(T)); await T.click("[data-k$='/wheel/veto']"); await wait(300); x = await see(T); ok("veto puts it out", !x.lit && !x.accept && x.cat);
  await T.js(() => { document.querySelector(".hub").click(); }); await wait(900); await T.open(); landed("refresh in the middle of a spin", await see(T));
  for (let round = 0; round < 4; round++) {
    await T.js(async () => { for (const a of osrs.now.accounts) await post("/api/osrs/wheel/veto", { account: a.name }); }); await wait(300);
    await T.js(() => { for (const a of osrs.now.accounts) wheelSpin(a.name, a.wheel); }); await wait(1200); await tab(T, "Five"); await wait(300); ok("still going on another tab", (await see(T)).going); await wait(4000);
    for (const n of ["Tester", "Twelve", "Two", "Five"]) { await tab(T, n); await wait(60); landed(`round ${round} ${n}`, await see(T)); }
  }
  await tab(T, "Tester"); await T.js(() => post("/api/osrs/wheel/veto", { account: "Tester" })); await wait(300);
  await T.js(() => document.querySelector(".hub").focus()); await T.key("\uE007"); await wait(2000); ok("the button keeps the focus", await T.js(() => document.activeElement.className === "hub")); await wait(3400); ok("then what was drawn has it", await T.js(() => document.activeElement.className === "offer")); landed("with the keyboard", await see(T));
  await T.click("[data-k$='/wheel/accept']"); await wait(400); console.log(JSON.stringify(await see(T)), await T.js(() => document.querySelector(".flow section").innerText.replace(/\n/g, " | ")));
  const w = T.plan().accounts[0].wheel; ok("accepted", !w.offer && (w.wanted || w.active.title !== "Finish the island quests"), JSON.stringify([w.active.title, w.wanted, w.log]));
  // the categories change in the middle of a spin; a refused spin
  await T.click(".hub"); await wait(600); const r = await T.mcp("set_osrs", { account: "Tester", wheel: { categories: ["One", "Two", "Three"], pool: [] } }); await wait(500); x = await see(T); ok("new categories end the spin", !r.isError && !x.going && ["One", "Two", "Three"].includes(x.cat), JSON.stringify(x)); await wait(4500); ok("and nothing odd later", !(await see(T)).going);
  await T.js(() => { window.f = fetch; window.fetch = async () => new Response("No luck", { status: 400 }); }); await T.click(".hub"); await wait(300); ok("a refused spin says so", await T.js(() => { window.fetch = f; return document.querySelector("#toast").textContent; }) === "No luck"); ok("and Spin works again", await T.js(() => !document.querySelector(".hub").ariaDisabled));
});
const fits = T => T.js(() => {
  const out = [], w = document.querySelector(".wheel"), b = w.getBoundingClientRect(), c = w.closest(".cols"), cb = c.getBoundingClientRect(), h = document.querySelector(".hub").getBoundingClientRect(), sec = w.closest("section").getBoundingClientRect(), z = w.currentCSSZoom || 1; if (c.scrollWidth > c.clientWidth + 1) out.push("scrolls sideways");
  if (b.left < sec.left - 1 || b.right > sec.right + 1) out.push("wheel wider than its column"); if (document.querySelector(".pin").getBoundingClientRect().right > cb.right + 1) out.push("pointer cut off");
  const R = b.width * .48, n = w.querySelectorAll("path").length, step = Math.PI / n; const cut = [];
  for (const t of w.querySelectorAll(".disc span")) { if (t.scrollHeight > t.clientHeight + 1 || t.scrollWidth > t.clientWidth + 1) cut.push(t.textContent); const r0 = 14 / 48 * R + (t.offsetWidth - Math.max(...[...(() => { const g = document.createRange(); g.selectNodeContents(t); return [t.offsetWidth]; })()])) * z; if (n > 2 && t.offsetHeight * z / 2 > r0 * Math.tan(step) * 1.25) out.push(`${t.textContent}: ${t.offsetHeight * z | 0} high, room for ${2 * r0 * Math.tan(step) | 0}`); }
  return { out, cut, wheel: Math.round(b.width / z), font: getComputedStyle(w.querySelector(".disc span")).fontSize, hub: Math.round(h.width / z), cols: Math.round(cb.width / z) + "x" + Math.round(cb.height / z) };
});
if (part === "sizes") {
  await run("large", [1, 1, 12, 12], [], async T => {
    for (const n of ["Tester", "Twelve", "Two", "Five"]) { await tab(T, n); await wait(100); const x = await fits(T); ok("fits " + n, !x.out.length, JSON.stringify(x)); await T.js(() => document.querySelector(".hub").click()); await wait(5300); await T.shot("large-" + n); }
    await T.click("#osrs"); await tab(T, "Tester"); await wait(300); const x = await fits(T); ok("opened over everything", !x.out.length, JSON.stringify(x)); await T.shot("opened"); await T.click("#osrs");
    for (const [w, h] of [[2560, 1080], [1920, 1080], [1280, 720], [700, 900]]) { await T.size(w, h); for (const n of ["Tester", "Twelve"]) { await tab(T, n); await wait(100); const x = await fits(T); ok(`${n} at ${w}`, !x.out.length, JSON.stringify(x)); } await T.shot("w" + w); }
  });
  for (const [k, p] of [["small", [1, 1, 4, 5]], ["low", [1, 1, 8, 4]], ["narrow", [1, 1, 3, 9]]]) await run(k, p, [], async T => {
    let x = await fits(T); ok("fits", !x.out.length, JSON.stringify(x)); await T.js(() => { const c = document.querySelector(".cols"), h = document.querySelector(".wheel"); c.scrollTop = 0; h.scrollIntoView({ block: "center" }); document.querySelector(".hub").click(); }); await wait(1000); await T.shot(k + "-turning"); await wait(4300);
    ok("no sideways scrolling after it", await T.js(() => { const c = document.querySelector(".cols"); return c.scrollWidth <= c.clientWidth; })); ok("what was drawn is in view", await T.js(() => { const b = document.querySelector(".drawn .offer"), r = b.getBoundingClientRect(); return b.contains(document.elementFromPoint(r.left + r.width / 2, r.top + 10)); })); await T.shot(k); await T.js(() => document.querySelector(".wheel").scrollIntoView({ block: "center" })); landed("lands", await see(T));
  });
}
if (part === "calm") {
  await run("at rest", [1, 1, 12, 12], [], async T => {
    await T.js(() => { window.frames_ = 0; const r = requestAnimationFrame; window.requestAnimationFrame = f => { frames_++; return r(f); }; });
    const rest = () => T.js(async () => { let n = 0; const o = new MutationObserver(m => n += m.length); o.observe(document.querySelector(".flow"), { subtree: true, childList: true, characterData: true, attributes: true }); const f = frames_; await new Promise(r => setTimeout(r, 4000)); o.disconnect(); return { changes: n, frames: frames_ - f, moving: document.querySelector(".wheel").getAnimations({ subtree: true }).length }; });
    let x = await rest(); ok("nothing runs before a spin", !x.changes && !x.frames && !x.moving, JSON.stringify(x)); await T.click(".hub"); await wait(5400); x = await rest(); ok("nor after one", !x.changes && !x.frames && !x.moving, JSON.stringify(x));
    await T.js(() => document.documentElement.style.setProperty("--accent", "#e0b040")); await T.shot("accent-gold"); await T.js(() => { document.documentElement.style.setProperty("--accent", "#d04848"); document.body.classList.add("wall"); document.documentElement.style.setProperty("--wall", "linear-gradient(120deg,#7a3b1c,#2d3a55 45%,#3f5a8a 70%,#223)"); }); await T.shot("accent-red-wall");
  });
  await run("picture", [1, 1, 9, 9], [], async T => { ok("motion is on", await T.js(() => !matchMedia("(prefers-reduced-motion:reduce)").matches)); await T.click(".hub"); await wait(700); await T.part("pic-turning", "[data-id=osrs]"); await wait(5000); await T.part("pic-landed", "[data-id=osrs]"); });
  await run("motion off", [1, 1, 12, 12], ["--force-prefers-reduced-motion"], async T => { ok("setting is on", await T.js(() => matchMedia("(prefers-reduced-motion:reduce)").matches)); for (let i = 0; i < 3; i++) { await T.click(".hub"); await wait(500); landed("straight to the answer", await see(T)); await T.click("[data-k$='/wheel/veto']"); await wait(300); } });
}
drv.kill(); console.log(bad ? `${bad} failed` : "all fine"); process.exit(bad ? 1 : 0);
