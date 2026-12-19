import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

const preloadApp: Plugin = {
  name: "preload-app",
  transformIndexHtml: {
    order: "post",
    handler: (_html, { chunk }) =>
      chunk?.dynamicImports.map((file) => ({
        tag: "link",
        attrs: { rel: "modulepreload", crossorigin: true, href: `/${file}` },
        injectTo: "head",
      })),
  },
};

const publishManuals: Plugin = {
  name: "publish-manuals",
  buildStart() {
    for (const name of ["user", "integration"]) {
      const fileName = `manuals/${name}.md`;
      this.emitFile({
        type: "asset",
        fileName,
        source: readFileSync(new URL(`./src/${fileName}`, import.meta.url)),
      });
    }
  },
  apply: "build",
};

// The Node serves the build from internal/webui/dist.
export default defineConfig({
  plugins: [react(), tailwindcss(), preloadApp, publishManuals],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  build: { outDir: "../../internal/webui/dist", emptyOutDir: true },
});
