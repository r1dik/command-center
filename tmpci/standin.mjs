// Stand-ins: AMP on 8099, GitHub releases on 9099. argv: version file
import http from "node:http"; import fs from "node:fs"; import crypto from "node:crypto";
http.createServer((q, s) => { let b = ""; q.on("data", d => b += d); q.on("end", () => {
  if (q.url.endsWith("Core/Login")) return s.end(JSON.stringify({ success: JSON.parse(b).password === "right pass", sessionID: "s" }));
  s.end(JSON.stringify([{ AvailableInstances: [{ InstanceID: "a", FriendlyName: "World", Module: "Minecraft", Running: true, AppState: 20 }] }])); }); }).listen(8099, "127.0.0.1");
http.createServer((q, s) => {
  const [v, f] = fs.readFileSync("C:\\standin.txt", "utf8").trim().split("|");
  if (q.url === "/file") return s.end(fs.readFileSync(f));
  const h = crypto.createHash("sha256").update(fs.readFileSync(f)).digest("hex");
  s.end(JSON.stringify({ tag_name: "v" + v, assets: [{ name: "ServerHelper.exe", browser_download_url: "http://127.0.0.1:9099/file", digest: "sha256:" + h }] }));
}).listen(9099, "127.0.0.1");
