import { defineConfig } from '@playwright/test'

const PORT = 4173
const mobile = { width: 390, height: 844 }
const desktop = { width: 1280, height: 800 }

// `pnpm e2e` builds the app and the checkout bundle, then serves dist/ with `vite preview`, which
// proxies /api to the backend on :8080 like the dev server. Only the `live` project needs that backend.
export default defineConfig({
  testDir: 'e2e',
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: [['list']],
  use: {
    baseURL: `http://localhost:${PORT}`,
    browserName: 'chromium',
    headless: true,
    trace: 'retain-on-failure',
  },
  webServer: {
    command: `pnpm build && pnpm preview --port ${PORT} --strictPort`,
    url: `http://localhost:${PORT}`,
    reuseExistingServer: false,
    timeout: 180_000,
  },
  projects: [
    { name: 'mobile-light', testMatch: /(mocked|embed)\.spec\.ts/, use: { viewport: mobile, colorScheme: 'light' } },
    { name: 'mobile-dark', testMatch: /mocked\.spec\.ts/, use: { viewport: mobile, colorScheme: 'dark' } },
    { name: 'desktop-light', testMatch: /mocked\.spec\.ts/, use: { viewport: desktop, colorScheme: 'light' } },
    { name: 'desktop-dark', testMatch: /mocked\.spec\.ts/, use: { viewport: desktop, colorScheme: 'dark' } },
    { name: 'live', testMatch: /live\.spec\.ts/, timeout: 300_000, use: { viewport: mobile, colorScheme: 'light' } },
  ],
})
