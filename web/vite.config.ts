import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { readFileSync } from "node:fs";

// In development the UI runs on Vite (port 5173) and talks to a local server.
// BOOKSERVER_URL points the proxy elsewhere, e.g. http://bookhost:8200.
const target = process.env.BOOKSERVER_URL ?? "http://127.0.0.1:8200";

// The libraries this UI is built from, with the versions actually installed,
// for the Server page.
const read = (path: string) => JSON.parse(readFileSync(new URL(path, import.meta.url), "utf8"));
const webLibraries = Object.keys(read("./package.json").dependencies)
  .sort()
  .map((name) => ({ name, version: read(`./node_modules/${name}/package.json`).version as string }));

export default defineConfig({
  plugins: [react()],
  define: { __WEB_LIBRARIES__: JSON.stringify(webLibraries) },
  server: {
    port: 5173,
    proxy: { "/api": { target, changeOrigin: true } },
  },
  build: { outDir: "dist", sourcemap: true, chunkSizeWarningLimit: 800 },
});
