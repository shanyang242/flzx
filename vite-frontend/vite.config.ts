import path from "path";

import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Keep the browser's Host (including the Vite port) for same-origin checks.
const devProxy = {
  target: process.env.FLZX_DEV_BACKEND || "http://127.0.0.1:6365",
  changeOrigin: false,
};

export default defineConfig({
  plugins: [react()],
  // The online demo is served from the docs site (VITE_BASE=/flzx/demo/).
  base: process.env.VITE_BASE || "/",
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  server: {
    port: 3000,
    host: "0.0.0.0",
    proxy: {
      "/api/v1/": devProxy,
      "/system-info": { ...devProxy, ws: true },
    },
  },
  build: {
    outDir: "dist",
    sourcemap: false,
  },
});
