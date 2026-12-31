/// <reference types="@vitest/browser-playwright" />
// Runs in the browser before every component test file. It loads the app's
// global stylesheet, so components get their real theme tokens and layout,
// and resets the theme to light and the shared selection to empty before
// each test. A test that needs the dark theme calls setTheme('dark') from
// ./theme.
import '@/assets/globals.css';
import { beforeEach } from 'vitest';
import { selectionStore } from '@/utils/stores/selection-store';
import { setTheme } from './theme';

beforeEach(() => {
  setTheme('light');
  selectionStore.reset();
});
