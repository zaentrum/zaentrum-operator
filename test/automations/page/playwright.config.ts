import { defineConfig, devices } from '@playwright/test';

// Run by ../automations.py, scenario page, which brings the platform up and
// gives BASE_URL, OUT and FAILED. A wait is for something to appear.
const out = process.env.OUT ?? 'out';

export default defineConfig({
  testDir: '.',
  outputDir: `${out}/failed`,
  forbidOnly: !!process.env.CI,
  retries: 0,
  workers: 1,
  timeout: 12 * 60_000,
  expect: { timeout: 60_000 },
  reporter: 'list',
  use: {
    ...devices['Desktop Chrome'],
    baseURL: process.env.BASE_URL,
    // The pictures for documentation: 1,440 by 900, twice the pixels.
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 2,
    colorScheme: 'light',
    contextOptions: { reducedMotion: 'reduce' },
    locale: 'en-GB',
    timezoneId: 'UTC',
    actionTimeout: 60_000,
    // the flow's code is read as a person takes it: copied
    permissions: ['clipboard-read', 'clipboard-write'],
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
});
