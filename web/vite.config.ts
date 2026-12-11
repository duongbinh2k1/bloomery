import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

const API = "http://127.0.0.1:8080";
const here = (p: string) => fileURLToPath(new URL(p, import.meta.url));

// The UI is embedded in the Go binary from internal/webui/dist (make web).
export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      "@gen": here("../gen/ts/bloomery/v1"),
    },
    // Generated code lives outside web/: resolve its runtime from here.
    dedupe: ["@bufbuild/protobuf"],
  },
  build: {
    outDir: here("../internal/webui/dist"),
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    fs: { allow: [here("..")] },
    // The server only takes cookies from its own origin: present the proxied
    // requests as coming from it.
    proxy: Object.fromEntries(
      ["/bloomery.v1.", "/auth/"].map((p) => [p, { target: API, changeOrigin: true, headers: { origin: API } }]),
    ),
  },
  test: { environment: "jsdom" },
});
