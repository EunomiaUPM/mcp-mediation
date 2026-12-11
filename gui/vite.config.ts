// Vite config for the mcp-dsagent console: React + TanStack Router (file routes), Tailwind 3 with the
// @eunomia/ui preset, and a same-origin proxy to the admin listener of mcp-dsagent.
import { fileURLToPath, URL } from "node:url";
import react from "@vitejs/plugin-react-swc";
import { tanstackRouter } from "@tanstack/router-plugin/vite";
import tailwind from "tailwindcss";
import autoprefixer from "autoprefixer";
import { defineConfig, loadEnv } from "vite";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), "MCPDS_");
  const admin = env.MCPDS_ADMIN_URL || "http://127.0.0.1:9464";
  // The embed mode builds the console served by the Go binary under /ui/ (internal/webui, -tags gui).
  const embed = mode === "embed";
  return {
    base: embed ? "/ui/" : "/",
    build: embed ? { outDir: "../internal/webui/dist", emptyOutDir: true } : {},
    plugins: [tanstackRouter({ target: "react", autoCodeSplitting: true }), react()],
    resolve: {
      alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
      dedupe: ["react", "react-dom", "react/jsx-runtime", "@tanstack/react-query", "@tanstack/react-router"],
    },
    css: { postcss: { plugins: [tailwind, autoprefixer] } },
    // @eunomia/ui stays out of the pre-bundle (its monaco workers use `?worker`), as in ds-agent's admin.
    optimizeDeps: { exclude: ["lucide-react", "@eunomia/ui"] },
    server: { port: 5373, proxy: { "/admin": { target: admin, changeOrigin: true }, "/metrics": { target: admin } } },
    preview: { port: 5373, proxy: { "/admin": { target: admin, changeOrigin: true } } },
  };
});
