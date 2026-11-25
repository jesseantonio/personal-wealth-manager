import { fileURLToPath } from "node:url";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// Em desenvolvimento (npm run dev), a API é a do Core que já está no ar pelo
// docker compose. Na entrega não há servidor de front: o resultado de
// "npm run build" é embutido no binário do Core.
const core = process.env.CORE_URL ?? "http://127.0.0.1:18080";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  server: {
    host: "127.0.0.1",
    proxy: { "/api": core },
  },
  build: { outDir: "dist", emptyOutDir: true },
});
