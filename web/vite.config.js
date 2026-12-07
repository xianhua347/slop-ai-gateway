import { defineConfig } from "vite";
export default defineConfig({
  server: {
    port: 5173,
    proxy: {
      "/admin/api": "http://127.0.0.1:3000",
      "/v1": "http://127.0.0.1:3000",
      "/healthz": "http://127.0.0.1:3000",
    },
  },
});
