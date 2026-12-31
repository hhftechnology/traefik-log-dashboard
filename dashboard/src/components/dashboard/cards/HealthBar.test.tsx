// The health bar shows each segment's count and the share of the first; an
// unknown count is "—" and no share is shown, never 100%.
import { describe, expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { setTheme } from '@/test/theme';
import { textContrast } from '@/test/contrast';
import HealthBar from './HealthBar';

const segments = (online: number | null, offline: number | null, unknown: number | null) => [
  { label: 'Online', count: online, color: 'var(--success)', variant: 'success' as const },
  { label: 'Offline', count: offline, color: 'var(--content-danger)', variant: 'destructive' as const },
  { label: 'Not checked', count: unknown, color: 'var(--content-subtle)', variant: 'neutral' as const },
];

describe('HealthBar', () => {
  it('shows counts and the share of the first segment', async () => {
    const screen = await render(<HealthBar label="Agents" shareLabel="online" segments={segments(3, 1, 0)} />);
    const card = screen.getByRole('group', { name: 'Agents' });
    await expect.element(card).toMatchTextContent('75% online');
    await expect.element(card).toMatchTextContent('3 Online');
    await expect.element(card).toMatchTextContent('1 Offline');
    await expect.element(card).toMatchTextContent('0 Not checked');
  });

  it('shows nothing known as unknown, not 100%', async () => {
    const screen = await render(<HealthBar label="Response mix" segments={segments(null, null, null)} />);
    const card = screen.getByRole('group', { name: 'Response mix' });
    await expect.element(card).toMatchTextContent('Not known for this range yet.');
    await expect.element(card).toMatchTextContent('— Online');
    await expect.element(card).not.toMatchTextContent('100%');
  });

  it('shows an empty range with its own text', async () => {
    const screen = await render(<HealthBar label="Agents" emptyText="No agents selected." segments={segments(0, 0, 0)} />);
    await expect.element(screen.getByText('No agents selected.')).toBeVisible();
  });

  it.each(['light', 'dark'] as const)('keeps the label readable in the %s theme', async (theme) => {
    setTheme(theme);
    const screen = await render(<HealthBar label="Agents" segments={segments(1, 0, 0)} />);
    expect(textContrast(screen.getByText('Agents', { exact: true }).element())).toBeGreaterThanOrEqual(4.5);
  });
});
