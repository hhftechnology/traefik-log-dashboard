// Builds the country outline sprite (T18.4) from Natural Earth's 1:110m
// countries (public domain, v5.1.2, commit f1890d9f): one <symbol id="cc-XX">
// per ISO 3166-1 alpha-2 code in a 24 x 24 box, written to
//   src/assets/country-outlines.svg            the sprite
//   src/assets/country-outlines.manifest.json  source, hashes and codes
//
// Usage:
//   node scripts/build-outlines.mjs [file.geojson]           write both files
//   node scripts/build-outlines.mjs [file.geojson] --verify  rebuild in memory, fail on any difference
//
// The input defaults to ~/.cache/tld-outlines/<commit>/ne_110m_admin_0_countries.geojson.
// Fetch it once (no upstream code runs):
//   curl -fL -o ~/.cache/tld-outlines/<commit>/ne_110m_admin_0_countries.geojson \
//     https://raw.githubusercontent.com/nvkelso/natural-earth-vector/<commit>/geojson/ne_110m_admin_0_countries.geojson
// The file's SHA-256 must match SOURCE.sha256 below.
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';

const SCRIPT_VERSION = 1;
const SOURCE = {
  name: 'Natural Earth 1:110m Admin 0 countries',
  license: 'Public domain (LICENSE.md at the pinned commit)',
  repository: 'https://github.com/nvkelso/natural-earth-vector',
  tag: 'v5.1.2',
  commit: 'f1890d9f152c896d250a77557a5751a93d494776',
  file: 'geojson/ne_110m_admin_0_countries.geojson',
  bytes: 838726,
  sha256: '6866c877d39cba9c357620878839b336d569f8c662d3cfab4cb1dbe2d39c977f',
};
// Features with no ISO code in either field; anything else unmapped fails the build.
const NO_CODE = new Set(['CYN', 'SOL']);

const BOX = 24;
const PAD = 1;
const KEEP_AREA = 0.02; // parts smaller than this share of the largest part are dropped
const NEAR = 0.35; // parts farther than this share of the largest part's size, through near parts, are dropped
const TOLERANCE = 0.3; // simplification, in output units
const DOT = 1.2; // a part whose box is smaller than this becomes a dot
const DOT_R = 0.9;

const args = process.argv.slice(2);
const verify = args.includes('--verify');
const input = args.find((a) => !a.startsWith('--')) ?? path.join(homedir(), '.cache', 'tld-outlines', SOURCE.commit, 'ne_110m_admin_0_countries.geojson');
const here = path.dirname(new URL(import.meta.url).pathname);
const spriteFile = path.join(here, '..', 'src', 'assets', 'country-outlines.svg');
const manifestFile = path.join(here, '..', 'src', 'assets', 'country-outlines.manifest.json');

const sha256 = (data) => createHash('sha256').update(data).digest('hex');
const fail = (message) => {
  console.error(`build-outlines: ${message}`);
  process.exit(1);
};

const raw = readFileSync(input);
if (raw.length !== SOURCE.bytes || sha256(raw) !== SOURCE.sha256) fail(`${input} is not the pinned file (want ${SOURCE.bytes} bytes, SHA-256 ${SOURCE.sha256})`);

function area(ring) {
  let a = 0;
  for (let i = 0, j = ring.length - 1; i < ring.length; j = i, i += 1) a += (ring[j][0] + ring[i][0]) * (ring[j][1] - ring[i][1]);
  return Math.abs(a) / 2;
}

function simplify(pts, tol) {
  if (pts.length < 3) return pts;
  const [a, b] = [pts[0], pts[pts.length - 1]];
  const [dx, dy] = [b[0] - a[0], b[1] - a[1]];
  const len = Math.hypot(dx, dy);
  let max = 0;
  let at = 0;
  for (let i = 1; i < pts.length - 1; i += 1) {
    const [x, y] = pts[i];
    const d = len ? Math.abs(dy * x - dx * y + b[0] * a[1] - b[1] * a[0]) / len : Math.hypot(x - a[0], y - a[1]);
    if (d > max) [max, at] = [d, i];
  }
  if (max <= tol) return [a, b];
  return [...simplify(pts.slice(0, at + 1), tol).slice(0, -1), ...simplify(pts.slice(at), tol)];
}

const num = (v) => String(Math.round(v * 10) / 10).replace(/^(-?)0\./, '$1.');

function bounds(rings) {
  let [x0, y0, x1, y1] = [Infinity, Infinity, -Infinity, -Infinity];
  for (const ring of rings) for (const [x, y] of ring) [x0, y0, x1, y1] = [Math.min(x0, x), Math.min(y0, y), Math.max(x1, x), Math.max(y1, y)];
  return { x0, y0, x1, y1, w: x1 - x0, h: y1 - y0 };
}

/** One country's path data, and whether any part became a dot. */
function outline(geometry) {
  let polys = geometry.type === 'MultiPolygon' ? geometry.coordinates : [geometry.coordinates];
  // Antimeridian: when the parts span more than half the world, move the
  // western longitudes east so Russia, Fiji or the USA stay in one piece.
  const lons = polys.flat(2).map((p) => p[0]);
  if (Math.max(...lons) - Math.min(...lons) > 180) polys = polys.map((poly) => poly.map((ring) => ring.map(([x, y]) => [x < 0 ? x + 360 : x, y])));
  const lats = polys.flat(2).map((p) => p[1]);
  const k = Math.max(0.2, Math.cos((((Math.max(...lats) + Math.min(...lats)) / 2) * Math.PI) / 180));
  const projected = polys.map((poly) => poly.map((ring) => ring.map(([x, y]) => [x * k, -y])));
  // Keep the parts near the largest one, through chains of near parts (an
  // archipelago stays whole), so a far territory such as French Guiana does
  // not shrink France to a dot. Then drop the parts too small to see.
  const areas = projected.map((poly) => area(poly[0]));
  const largest = Math.max(...areas);
  const boxes = projected.map((poly) => bounds([poly[0]]));
  const seed = areas.indexOf(largest);
  const reach = NEAR * Math.max(boxes[seed].w, boxes[seed].h);
  const gap = (a, b) => Math.hypot(Math.max(0, a.x0 - b.x1, b.x0 - a.x1), Math.max(0, a.y0 - b.y1, b.y0 - a.y1));
  const near = new Set([seed]);
  for (let grew = true; grew; ) {
    grew = false;
    boxes.forEach((box, i) => {
      if (!near.has(i) && [...near].some((j) => gap(box, boxes[j]) <= reach)) {
        near.add(i);
        grew = true;
      }
    });
  }
  const kept = projected
    .filter((_, i) => near.has(i))
    .map((poly) => poly.filter((ring) => area(ring) >= largest * KEEP_AREA))
    .filter((poly) => poly.length > 0 && area(poly[0]) >= largest * KEEP_AREA);
  const b = bounds(kept.map((poly) => poly[0]));
  const s = (BOX - 2 * PAD) / Math.max(b.w, b.h);
  const [ox, oy] = [(BOX - b.w * s) / 2, (BOX - b.h * s) / 2];
  const fit = (ring) => ring.map(([x, y]) => [(x - b.x0) * s + ox, (y - b.y0) * s + oy]);
  let d = '';
  let dotted = false;
  for (const poly of kept) {
    const outer = fit(poly[0]);
    const ob = bounds([outer]);
    if (Math.max(ob.w, ob.h) < DOT) {
      const [cx, cy] = [(ob.x0 + ob.x1) / 2, (ob.y0 + ob.y1) / 2];
      d += `M${num(cx - DOT_R)} ${num(cy)}a${num(DOT_R)} ${num(DOT_R)} 0 1 0 ${num(2 * DOT_R)} 0a${num(DOT_R)} ${num(DOT_R)} 0 1 0 ${num(-2 * DOT_R)} 0Z`;
      dotted = true;
      continue;
    }
    for (const ring of poly.map(fit)) {
      const pts = [];
      for (const [x, y] of simplify(ring, TOLERANCE)) {
        const p = [num(x), num(y)];
        const last = pts[pts.length - 1];
        if (!last || last[0] !== p[0] || last[1] !== p[1]) pts.push(p);
      }
      if (pts.length > 1 && pts[0][0] === pts[pts.length - 1][0] && pts[0][1] === pts[pts.length - 1][1]) pts.pop();
      if (pts.length < 3) continue;
      d += `M${pts[0].join(' ')}L${pts.slice(1).map((p) => p.join(' ')).join(' ')}Z`;
    }
  }
  return { d, dotted };
}

const symbols = new Map();
const dots = [];
const skipped = [];
for (const f of JSON.parse(raw.toString('utf8')).features) {
  const p = f.properties;
  const code = [p.ISO_A2_EH, p.ISO_A2].find((c) => /^[A-Z]{2}$/.test(c ?? ''));
  if (!code) {
    if (!NO_CODE.has(p.ADM0_A3)) fail(`feature ${p.ADM0_A3} (${p.NAME}) has no ISO alpha-2 code`);
    skipped.push(p.ADM0_A3);
    continue;
  }
  if (symbols.has(code)) fail(`two features for ${code}`);
  const { d, dotted } = outline(f.geometry);
  if (!d) fail(`${code} has no outline left after simplification`);
  if (dotted) dots.push(code);
  symbols.set(code, d);
}
const codes = [...symbols.keys()].sort();
const sprite =
  `<svg xmlns="http://www.w3.org/2000/svg" aria-hidden="true" focusable="false">` +
  `<!-- Generated by scripts/build-outlines.mjs v${SCRIPT_VERSION} from ${SOURCE.name} ${SOURCE.tag} (public domain). Do not edit. -->\n` +
  codes.map((c) => `<symbol id="cc-${c}" viewBox="0 0 ${BOX} ${BOX}"><path fill-rule="evenodd" d="${symbols.get(c)}"/></symbol>\n`).join('') +
  '</svg>\n';
const manifest =
  JSON.stringify(
    {
      source: SOURCE,
      script: { file: 'scripts/build-outlines.mjs', version: SCRIPT_VERSION, keepArea: KEEP_AREA, near: NEAR, tolerance: TOLERANCE, box: BOX },
      sprite: { file: 'src/assets/country-outlines.svg', bytes: Buffer.byteLength(sprite), sha256: sha256(sprite) },
      codes,
      dots: dots.sort(),
      skipped: skipped.sort(),
    },
    null,
    2,
  ) + '\n';

if (verify) {
  const same = (file, text) => {
    try {
      return readFileSync(file, 'utf8') === text;
    } catch {
      return false;
    }
  };
  if (!same(spriteFile, sprite) || !same(manifestFile, manifest)) fail('the committed sprite or manifest differs from a fresh build; run without --verify');
  console.log(`verified: ${codes.length} outlines, sprite ${Buffer.byteLength(sprite)} bytes, SHA-256 ${sha256(sprite)}`);
} else {
  writeFileSync(spriteFile, sprite);
  writeFileSync(manifestFile, manifest);
  console.log(`${codes.length} outlines (${dots.length} with dots, ${skipped.length} features without a code), sprite ${Buffer.byteLength(sprite)} bytes`);
}
