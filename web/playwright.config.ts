// Browser end-to-end tests (web/e2e): the real server binary with a fresh,
// empty data folder, driven in WebKit (the engine of Safari, the owner's
// browser). Start them with `scripts/test.sh e2e`, which builds the UI and
// the server, writes the test EPUBs and sets the E2E_* variables used here.
import { defineConfig, devices } from "@playwright/test";

const port = Number(process.env.E2E_PORT ?? 8299);
const need = (k: string) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set: run the e2e tests with scripts/test.sh e2e`);
  return v;
};

export default defineConfig({
  testDir: "e2e",
  // One server for the whole run, so one test at a time. Each test starts
  // with an empty library (e2e/helpers.ts) and works in any order.
  workers: 1,
  fullyParallel: false,
  forbidOnly: true,
  retries: 0, // flaky means broken (docs/testing.md)
  timeout: 30_000,
  expect: { timeout: 10_000 },
  reporter: [["list"]],
  outputDir: process.env.E2E_OUT ?? "test-results",
  use: {
    baseURL: `http://127.0.0.1:${port}`,
    trace: "off",
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "webkit", use: { ...devices["Desktop Safari"], viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 } },
  ],
  webServer: {
    command: `"${need("E2E_BIN")}" -addr 127.0.0.1:${port} -data "${need("E2E_DATA")}" -ui-dir "${need("E2E_UI")}"`,
    url: `http://127.0.0.1:${port}/api/health`,
    reuseExistingServer: false,
    timeout: 60_000,
    stdout: "ignore",
    stderr: "pipe",
  },
});
