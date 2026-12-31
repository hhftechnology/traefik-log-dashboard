// The 12- or 24-hour choice (#210) is the user's, kept across reloads, and
// applies wherever times are shown through the shared formatter.
import { expect, test } from '@playwright/test';
import { mockApi } from './support/api-mocks';

test('the time format choice persists across a reload', async ({ page }) => {
  await mockApi(page);
  await page.goto('settings/account');
  await expect(page.getByRole('heading', { name: 'Account' })).toBeVisible();
  const sample = page.getByTestId('time-format-sample');

  await page.getByRole('radio', { name: '24-hour' }).click();
  await expect(sample).toHaveText('Times look like 15:30.');
  await page.reload();
  await expect(page.getByRole('radio', { name: '24-hour' })).toBeChecked();
  await expect(sample).toHaveText('Times look like 15:30.');

  await page.getByRole('radio', { name: '12-hour' }).click();
  await expect(sample).toHaveText('Times look like 03:30 PM.');
  await page.getByRole('radio', { name: 'Automatic' }).click();
  await expect(sample).toContainText('Automatic follows your browser');
});
