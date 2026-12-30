// The server owns alert evaluation and delivery (T13.1–T13.3). This test
// reads every source file the browser bundle can include and fails when one
// of them could evaluate rules or reach a notification channel itself: the
// retired in-browser engine and notification service, the agent's notify
// relay, or code that builds a Discord, Slack or Telegram body.
import { readdirSync, readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import path from 'node:path';

const src = path.resolve(__dirname, '..');

function sources(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === 'node_modules' || entry.name === 'yads' || entry.name === 'test') continue;
      out.push(...sources(full));
    } else if (/\.(ts|tsx)$/.test(entry.name) && !/\.(test|spec)\.tsx?$/.test(entry.name) && !entry.name.endsWith('.d.ts')) {
      out.push(full);
    }
  }
  return out;
}

const FORBIDDEN: Array<[string, RegExp]> = [
  ['the agent notify relay', /\/api\/notify\b/],
  ['a Discord webhook host', /discord(app)?\.com\/api\/webhooks/i],
  ['the Telegram Bot API', /api\.telegram\.org/i],
  ['a Slack webhook host', /hooks\.slack\.com/i],
  ['a Discord embed body', /\ballowed_mentions\b|\bembeds\s*:/],
  ['a Telegram message body', /\bparse_mode\b|\bdisable_web_page_preview\b/],
  ['the retired alert engine', /\bevaluateAlerts\b/],
  ['the retired notification service', /\bdispatchAlertNotifications\b|\bsendNotification\b/],
];

describe('no browser-side alert dispatch', () => {
  const files = sources(src);

  it('finds the app sources', () => {
    expect(files.length).toBeGreaterThan(50);
  });

  it('has no in-browser alert engine or notification service', () => {
    const names = files.map((f) => path.relative(src, f).split(path.sep).join('/'));
    expect(names).not.toContain('utils/alert-engine.ts');
    expect(names).not.toContain('utils/notification-service.ts');
  });

  it('builds no notification payload and calls no channel', () => {
    const hits: string[] = [];
    for (const file of files) {
      const text = readFileSync(file, 'utf8');
      for (const [what, pattern] of FORBIDDEN) {
        if (pattern.test(text)) hits.push(`${path.relative(src, file)}: ${what}`);
      }
    }
    expect(hits).toEqual([]);
  });
});
