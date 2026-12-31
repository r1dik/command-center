"use strict";
const $ = id => document.getElementById(id);
const count = (n, what) => `${n} ${what}${n === 1 ? "" : "s"}`;
let ended = "", editing = false, known = false;

function when(ms) {
  const d = new Date(ms), t = d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  return d.toDateString() === new Date().toDateString() ? t : d.toLocaleDateString([], { weekday: "long", month: "long", day: "numeric" }) + ", " + t;
}

function fact(id, good, text) { $(id).className = "fact " + (good ? "ok" : good === false ? "bad" : ""); $(id).lastElementChild.textContent = text; }

function end(text) {
  ended = text; document.title = "Server helper, closed"; $("all").hidden = true; $("line").textContent = text;
}

function form(open) { editing = open; $("login").hidden = !open; $("change-row").hidden = open; $("login-say").textContent = ""; }

function show(s) {
  $("line").textContent = `Running since ${when(s.since)}. Version ${s.version}.`;
  $("address").value = s.address; $("key").value = s.key;
  fact("docker", !s.docker, s.docker ? "Docker: " + s.docker : count(s.containers, "Docker container"));
  fact("amp", s.amp === "none" ? null : !s.amp, s.amp === "none" ? "No AMP login yet. Add one to see your game servers." : s.amp || `${count(s.servers, "game server")} in AMP, logged in as ${s.ampUser}`);
  $("change").textContent = s.amp === "none" ? "Add an AMP login" : "Change the AMP login";
  $("kept").textContent = s.kept === "task" ? "It starts when you sign in to Windows here, and comes back within a minute if it ever closes."
    : s.kept === "signin" ? "It starts when you sign in to Windows here. Task Scheduler isn't allowed for this account, so if it ever closes, open ServerHelper.exe again."
    : "Windows didn't let it start by itself. After a restart, open ServerHelper.exe again.";
  $("log").textContent = s.log.join("\n");
  $("all").hidden = false; known = true;
}

async function look() {
  if (ended) return;
  let r;
  try { r = await fetch("/api/state"); } catch { r = null; }
  if (ended) return;
  if (r?.ok) show(await r.json());
  else if (known || r) end("The helper has closed or was updated. Open ServerHelper.exe to see it again.");
}

async function post(path, body) {
  const r = await fetch(path, { method: "POST", body: JSON.stringify(body || {}) });
  if (!r.ok) throw new Error((await r.text()).trim());
}

for (const b of document.querySelectorAll("[data-copy]")) b.onclick = async () => {
  try { await navigator.clipboard.writeText($(b.dataset.copy).value); b.textContent = "Copied"; } catch { b.textContent = "Couldn't copy"; }
  setTimeout(() => { b.textContent = "Copy"; }, 1600);
};
$("show").onclick = () => { const hide = $("key").type === "text"; $("key").type = hide ? "password" : "text"; $("show").textContent = hide ? "Show" : "Hide"; };
$("change").onclick = () => { form(true); $("user").focus(); };
$("cancel").onclick = () => { form(false); $("pass").value = ""; };
$("login").onsubmit = async e => {
  e.preventDefault(); $("save").disabled = true; $("save").textContent = "Trying it"; $("login-say").textContent = "";
  try { await post("/api/amp", { user: $("user").value, pass: $("pass").value }); $("pass").value = ""; form(false); await look(); }
  catch (x) { $("login-say").textContent = x.message; }
  $("save").disabled = false; $("save").textContent = "Log in to AMP";
};

// The first press asks, the second does it.
function twice(id, sure, warning, fn) {
  const b = $(id), name = b.textContent; let timer;
  b.onclick = async () => {
    if (!b.classList.contains("sure")) {
      b.classList.add("sure"); b.textContent = sure; $("stop-say").textContent = warning;
      timer = setTimeout(() => { b.classList.remove("sure"); b.textContent = name; $("stop-say").textContent = ""; }, 8000);
      return;
    }
    clearTimeout(timer); b.disabled = true;
    try { await fn(); } catch (x) { $("stop-say").textContent = x.message; }
    b.disabled = false; b.classList.remove("sure"); b.textContent = name;
  };
}
twice("stop", "Press again to stop", "Command Center can't see this server until you open ServerHelper.exe again.", async () => { await post("/api/stop"); end("Stopped. Open ServerHelper.exe to start it again."); });
twice("remove", "Press again to remove", "This also deletes its key and the saved AMP login from this server.", async () => { await post("/api/remove"); $("line").textContent = "Removing it…"; $("all").hidden = true; ended = "removed"; });

look(); setInterval(look, 5000);
