// Local stand-ins used during baseline captures, all on 127.0.0.1:
// - an alert webhook receiver that records each payload as one JSON line;
// - a GeoIP provider that answers in the ipwho.is response shape with
//   made-up locations derived from the address, so no lookup leaves the host;
// - a slow proxy in front of an agent, for the dashboard's loading state.
import http from 'node:http';
import fs from 'node:fs';

const [, , stubPort, slowPort, slowTarget, delayMs, outFile] = process.argv;
if (!outFile) {
  console.error('usage: stub-server.mjs <stub-port> <slow-port> <slow-target-url> <delay-ms> <out.jsonl>');
  process.exit(2);
}

const PLACES = [
  { country_code: 'DE', country: 'Germany', city: 'Berlin', latitude: 52.52, longitude: 13.405 },
  { country_code: 'US', country: 'United States', city: 'Denver', latitude: 39.7392, longitude: -104.9903 },
  { country_code: 'JP', country: 'Japan', city: 'Osaka', latitude: 34.6937, longitude: 135.5023 },
  { country_code: 'BR', country: 'Brazil', city: 'Recife', latitude: -8.0476, longitude: -34.877 },
  { country_code: 'IN', country: 'India', city: 'Pune', latitude: 18.5204, longitude: 73.8567 },
  { country_code: 'AU', country: 'Australia', city: 'Perth', latitude: -31.9505, longitude: 115.8605 },
];

function placeFor(ip) {
  let sum = 0;
  for (const ch of ip) sum = (sum * 31 + ch.charCodeAt(0)) >>> 0;
  return PLACES[sum % PLACES.length];
}

function readBody(req) {
  return new Promise((resolve) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
  });
}

const stub = http.createServer(async (req, res) => {
  const url = new URL(req.url, 'http://127.0.0.1');
  if (req.method === 'POST' && url.pathname.startsWith('/hook/')) {
    const body = await readBody(req);
    let parsed;
    try { parsed = JSON.parse(body); } catch { parsed = body; }
    fs.appendFileSync(outFile, JSON.stringify({ channel: url.pathname.slice('/hook/'.length), body: parsed }) + '\n');
    res.writeHead(url.pathname === '/hook/discord' ? 204 : 200, { 'Content-Type': 'application/json' });
    res.end(url.pathname === '/hook/discord' ? undefined : JSON.stringify({ ok: true }));
    return;
  }
  if (req.method === 'GET' && url.pathname.startsWith('/geo/')) {
    const ip = decodeURIComponent(url.pathname.slice('/geo/'.length));
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ ip, success: true, ...placeFor(ip) }));
    return;
  }
  res.writeHead(404, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify({ error: 'not found' }));
});

const target = new URL(slowTarget);
const slow = http.createServer((req, res) => {
  setTimeout(() => {
    const upstream = http.request({
      host: target.hostname, port: target.port, path: req.url, method: req.method, headers: req.headers,
    }, (up) => {
      res.writeHead(up.statusCode ?? 502, up.headers);
      up.pipe(res);
    });
    upstream.on('error', () => { res.writeHead(502); res.end(); });
    req.pipe(upstream);
  }, Number(delayMs));
});

stub.listen(Number(stubPort), '127.0.0.1');
slow.listen(Number(slowPort), '127.0.0.1');
