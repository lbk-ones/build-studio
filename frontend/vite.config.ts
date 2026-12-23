import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
import wails from "@wailsio/runtime/plugins/vite";
import { dialectKeywords } from "./src/database/dialectKeywords";

// https://vitejs.dev/config/
export default defineConfig({
  // Generate only the keyword lists up front. The full SQL formatter
  // stays in its lazy chunk until the user asks to format a statement.
  define: { __DIALECT_KEYWORDS__: JSON.stringify(dialectKeywords()) },
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  plugins: [vue(), wails("./bindings")],
});
