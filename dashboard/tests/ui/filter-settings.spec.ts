// The filter settings page: it sits in the same frame as the other settings,
// refuses a value it can't use and says why, and resets only after a dialog.
import { expect, test } from '@playwright/test';
import { mockSessions, viewerA } from './support/auth';

test.beforeEach(async ({ page }) => {
  await mockSessions(page, { signedIn: viewerA });
  await page.goto('settings/filters');
  await expect(page.getByRole('heading', { name: 'Log filters and settings', level: 1 })).toBeVisible();
});

test('has the navigation, with Filters as the current page', async ({ page }) => {
  const nav = page.getByRole('navigation', { name: 'Main' });
  await expect(nav.getByRole('link', { name: 'Filters', exact: true })).toHaveAttribute('aria-current', 'page');
});

test('adds a status code once, and says why a value is refused', async ({ page }) => {
  const field = page.getByRole('textbox', { name: 'Excluded status codes' });
  await field.fill('42');
  await field.press('Enter');
  await expect(page.getByText('Enter a status code from 100 to 599.')).toBeVisible();

  await field.fill('404');
  await page.getByRole('button', { name: 'Add status code to exclude' }).click();
  const list = page.getByRole('list', { name: 'Excluded status codes' });
  await expect(list.getByRole('listitem')).toHaveCount(1);
  await expect(field).toHaveValue('');

  await field.fill('404');
  await field.press('Enter');
  await expect(page.getByText('404 is already in the list.')).toBeVisible();
  await expect(list.getByRole('listitem')).toHaveCount(1);

  await list.getByRole('button', { name: 'Stop excluding 404' }).click();
  await expect(page.getByText('No status codes excluded')).toBeVisible();
});

test('keeps an address in one form and survives a reload', async ({ page }) => {
  const field = page.getByRole('textbox', { name: 'Excluded IP Addresses' });
  await field.fill('2001:DB8:0::7');
  await field.press('Enter');
  await page.reload();
  await expect(page.getByRole('list', { name: 'Excluded IP Addresses' })).toContainText('2001:db8::7');
});

test('resets only once the dialog is confirmed', async ({ page }) => {
  const bots = page.getByRole('checkbox', { name: 'Exclude bots and crawlers' });
  await bots.click();
  await expect(bots).toBeChecked();

  await page.getByRole('button', { name: 'Reset all' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  await expect(bots).toBeChecked();

  await page.getByRole('button', { name: 'Reset all' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Reset all' }).click();
  await expect(bots).not.toBeChecked();
});
