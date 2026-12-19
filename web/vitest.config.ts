// Unit and component tests (npm test). Kept apart from vite.config.ts so the
// production build never loads anything test related.
import { defineConfig, mergeConfig } from "vitest/config";
import viteConfig from "./vite.config.ts";

// Relative times and dates are checked in one fixed zone (Europe/Vienna) and
// one locale, whatever the machine says. Set before the workers start so they
// inherit it.
process.env.TZ = "Europe/Vienna";
process.env.LC_ALL = "en_US.UTF-8";

export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      environment: "jsdom",
      include: ["src/**/*.test.{ts,tsx}", "bench/**/*.test.ts"],
      setupFiles: ["./src/test/setup.ts"],
      env: { TZ: "Europe/Vienna", LC_ALL: "en_US.UTF-8" },
      restoreMocks: true,
      unstubGlobals: true,
      css: false,
      testTimeout: 10_000,
      coverage: {
        provider: "v8",
        include: ["src/**/*.{ts,tsx}"],
        exclude: ["src/**/*.test.{ts,tsx}", "src/test/**", "src/api/schema.d.ts", "src/main.tsx"],
        reporter: ["text-summary", "text"],
        // Tests kept failing on purpose (// BUG:) must not hide the report.
        reportOnFailure: true,
      },
    },
  }),
);
