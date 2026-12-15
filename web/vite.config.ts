import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// In development the UI runs on Vite (port 5173) and talks to a local server.
// BOOKSERVER_URL points the proxy elsewhere, e.g. http://bookhost:8200.
const target = process.env.BOOKSERVER_URL ?? "http://127.0.0.1:8200";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: { "/api": { target, changeOrigin: true } },
  },
  build: { outDir: "dist", sourcemap: true, chunkSizeWarningLimit: 800 },
});
