import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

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
    proxy: {
      "/bloomery.v1.": "http://127.0.0.1:8080",
      "/auth/": "http://127.0.0.1:8080",
    },
  },
  test: { environment: "jsdom" },
});
