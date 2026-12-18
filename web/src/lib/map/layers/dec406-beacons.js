// 406 MHz beacons (dec406 module) on the Live Map: the dec406-web beacon
// layer fed from /api/dec406/beacons, refreshed on the live stream. Does
// nothing visible when the 406 MHz module is off.

import maplibregl from 'maplibre-gl';
import { createBeaconLayer } from '@dec406/beaconLayer.js';
import { statusLabel } from '@dec406/labels.js';

// focusHex: centre on this beacon once loaded (link from the 406 MHz page).
export function mountDec406BeaconsLayer(map, { visible = true, onselect = null, focusHex = null } = {}) {
  const layer = createBeaconLayer(maplibregl, map, { label: statusLabel, onselect, fitOnFirst: false });
  layer.setVisible(visible);
  let stream = null;
  let timer = null;
  let stopped = false;

  async function load() {
    try {
      const response = await fetch('/api/dec406/beacons', { credentials: 'same-origin' });
      if (!response.ok || stopped) return;
      layer.update(await response.json());
      if (focusHex) {
        const hex = focusHex;
        focusHex = null;
        const show = () => layer.focus(hex);
        if (map.isStyleLoaded()) show();
        else map.once('idle', show);
      }
    } catch {
      // module off or graywolf restarting: the next event or reload retries
    }
  }

  // a burst of events gives one reload
  function soon() {
    clearTimeout(timer);
    timer = setTimeout(load, 500);
  }

  load();
  stream = new EventSource('/api/dec406/stream');
  stream.onmessage = (m) => {
    try {
      const e = JSON.parse(m.data);
      if (e.event === 'frame' || e.event === 'alert') soon();
    } catch {
      // not an event
    }
  };

  return {
    setVisible: (v) => layer.setVisible(v),
    destroy() {
      stopped = true;
      clearTimeout(timer);
      stream?.close();
      layer.destroy();
    },
  };
}
