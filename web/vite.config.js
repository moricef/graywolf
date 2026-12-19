import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { execFileSync } from 'node:child_process';

// The 406 MHz page comes from the dec406-web Go module, at the version that
// go.mod pins for the server side. DEC406_UI points to a working copy's
// dec406-web/ui/src instead. svelte and maplibre-gl are deduplicated so it
// shares graywolf's copies.
const dec406UI = process.env.DEC406_UI || (() => {
  const module = 'github.com/moricef/dec406/dec406-web';
  execFileSync('go', ['mod', 'download', module], { cwd: '..' });
  const dir = execFileSync('go', ['list', '-m', '-f', '{{.Dir}}', module], { cwd: '..', encoding: 'utf8' });
  return `${dir.trim()}/ui/src`;
})();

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
