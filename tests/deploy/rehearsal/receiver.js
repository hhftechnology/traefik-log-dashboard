// A local webhook receiver for the rehearsals. It counts alert deliveries
// and never forwards anything. It runs in the pinned v3 dashboard image,
// which has Node, so the rehearsal pulls nothing else:
//   node receiver.js   (reads /receiver/tls/{cert,key}.pem)
// It answers on 8080 (http, for v3, which accepts http targets) and 8443
// (https, for v4, which only accepts https webhooks). Every POST adds one
// JSON line to /receiver/out/deliveries.jsonl:
//   {"at", "path", "version", "rule", "windowStart", "windowEnd", "bytes"}
// version is v4 when the body has v4's ruleName, v3 when it has v3's
// metadata.alert_rule_name, and other when it has neither.
'use strict';

const fs = require('fs');
const http = require('http');
const https = require('https');

const out = process.env.RECEIVER_OUT || '/receiver/out/deliveries.jsonl';

function record(path, raw) {
  let body = {};
  try {
    body = JSON.parse(raw);
  } catch {
    body = {};
  }
  const meta = body && typeof body.metadata === 'object' && body.metadata ? body.metadata : {};
  let entry;
  if (typeof body.ruleName === 'string') {
    entry = { version: 'v4', rule: body.ruleName, windowStart: body.windowStart, windowEnd: body.windowEnd };
  } else if (typeof meta.alert_rule_name === 'string') {
    entry = { version: 'v3', rule: meta.alert_rule_name, windowStart: meta.window_start, windowEnd: meta.window_end };
  } else {
    entry = { version: 'other', rule: null, windowStart: null, windowEnd: null };
  }
  entry = { at: new Date().toISOString(), path, ...entry, bytes: raw.length };
  fs.appendFileSync(out, JSON.stringify(entry) + '\n');
}

function handler(req, res) {
  if (req.method === 'GET') {
    res.writeHead(200, { 'Content-Type': 'text/plain' });
    res.end('ok\n');
    return;
  }
  const chunks = [];
  let size = 0;
  req.on('data', (c) => {
    size += c.length;
    if (size <= 1 << 20) chunks.push(c);
  });
  req.on('end', () => {
    record(req.url, Buffer.concat(chunks).toString('utf8'));
    res.writeHead(204);
    res.end();
  });
}

http.createServer(handler).listen(8080);
https
  .createServer(
    { cert: fs.readFileSync('/receiver/tls/cert.pem'), key: fs.readFileSync('/receiver/tls/key.pem') },
    handler,
  )
  .listen(8443);
console.log('receiver listening on 8080 (http) and 8443 (https)');
