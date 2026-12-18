import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { fileURLToPath } from 'node:url';

// The 406 MHz page comes from a dec406-web checkout (DEC406_UI, default: the
// author's tree); svelte and maplibre-gl are deduplicated so it shares
// graywolf's copies instead of bundling its own.
const dec406UI = process.env.DEC406_UI ||
  fileURLToPath(new URL('../../../COSPAS-SARSAT/balise_406MHz/dec406_V10.2/dec406-web/ui/src', import.meta.url));

export default defineConfig({
  plugins: [svelte()],
  resolve: {
    alias: { '@dec406': dec406UI },
    dedupe: ['svelte', 'maplibre-gl'],
  },
  build: {
    outDir: 'dist',
    emptyOutDir: false,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (
            id.includes('node_modules/maplibre-gl') ||
            id.includes('node_modules/pmtiles') ||
            id.includes('node_modules/@mapbox/') ||
            id.includes('/src/lib/map/') ||
            id.includes('/src/lib/maps/')
          ) {
            return 'vendor-map';
          }
        },
      },
    },
  },
  server: {
    proxy: {
      '/api': {
        target: 'http://localhost:8081',
        ws: true,
        changeOrigin: false,
      },
    },
  },
});
