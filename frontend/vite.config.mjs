import { readFileSync } from "node:fs";
import { defineConfig } from "vite";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [
    tailwindcss(),
    {
      name: "novnc-license",
      apply: "build",
      generateBundle() {
        const root = new URL("../", import.meta.resolve("@novnc/novnc"));
        const read = path => readFileSync(new URL(path, root), "utf8");
        const { version } = JSON.parse(read("package.json"));
        this.emitFile({
          type: "asset",
          fileName: "third-party/novnc.txt",
          source: [
            "Source for noVNC " + version + "\nhttps://github.com/novnc/noVNC/tree/v" + version,
            read("LICENSE.txt"), read("docs/LICENSE.MPL-2.0"), read("vendor/pako/LICENSE"),
          ].join("\n\n"),
        });
      },
    },
  ],
  server: {
    strictPort: true,
    proxy: {
      "/api": { target: "http://127.0.0.1:8080", ws: true },
      "/health": "http://127.0.0.1:8080",
    },
  },
});
