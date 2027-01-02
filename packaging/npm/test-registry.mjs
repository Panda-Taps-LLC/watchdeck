// A stand-in for the npm registry, for scripts/test-npm.sh: serves the
// tarballs in a directory (packed with `npm pack`) on 127.0.0.1 and answers
// 404 for everything else. Read-only; a publish gets a 405.
//
// Usage: node test-registry.mjs <tarball-dir> <port-file> <request-log>
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

const [dir, portFile, log] = process.argv.slice(2);
const packages = new Map();
const tarballs = new Map();
for (const f of fs.readdirSync(dir).filter((f) => f.endsWith(".tgz"))) {
  const file = path.join(dir, f);
  const data = fs.readFileSync(file);
  const meta = JSON.parse(execFileSync("tar", ["-xzOf", file, "package/package.json"]));
  tarballs.set(`/-/${f}`, data);
  packages.set(meta.name, { meta, file: f, integrity: "sha512-" + createHash("sha512").update(data).digest("base64") });
}

const server = http.createServer((req, res) => {
  const url = decodeURIComponent(req.url.split("?")[0]);
  fs.appendFileSync(log, `${req.method} ${url}\n`);
  const send = (code, body, type = "application/json") => {
    res.writeHead(code, { "Content-Type": type, "X-Content-Type-Options": "nosniff" });
    res.end(body);
  };
  if (req.method !== "GET") return send(405, "{}");
  if (tarballs.has(url)) return send(200, tarballs.get(url), "application/octet-stream");
  const p = packages.get(url.slice(1));
  if (!p) return send(404, '{"error":"Not found"}');
  const tarball = `http://127.0.0.1:${server.address().port}/-/${p.file}`;
  send(200, JSON.stringify({
    name: p.meta.name,
    "dist-tags": { latest: p.meta.version },
    versions: { [p.meta.version]: { ...p.meta, dist: { tarball, integrity: p.integrity } } },
  }));
});
server.listen(0, "127.0.0.1", () => fs.writeFileSync(portFile, String(server.address().port)));
