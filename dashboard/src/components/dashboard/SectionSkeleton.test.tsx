// Every tab has a loading view: busy, named for a screen reader, with
// nothing in it to focus, and no wider than a phone.
import { expect, it } from 'vitest';
import { render } from 'vitest-browser-react';
import { DASHBOARD_TABS } from '@/utils/explore';
import { FiguresSkeleton, SectionSkeleton } from './SectionSkeleton';

it.each(DASHBOARD_TABS)('the %s tab loads as a busy, named region that fits a phone', async (tab) => {
  const screen = await render(
    <div style={{ width: 358 }}>
      <SectionSkeleton tab={tab} />
    </div>,
  );
  const status = screen.getByRole('status');
  await expect.element(status).toHaveAttribute('aria-busy', 'true');
  expect(status.element().textContent).toBe('Loading…');
  expect(screen.container.querySelectorAll('a, button, input, [tabindex]')).toHaveLength(0);
  const box = screen.container.firstElementChild!;
  expect(box.scrollWidth).toBeLessThanOrEqual(box.clientWidth);
});

it('says what is loading when it is told', async () => {
  const screen = await render(<FiguresSkeleton tab="overview" label="Loading summaries…" />);
  await expect.element(screen.getByText('Loading summaries…')).toBeInTheDocument();
});
