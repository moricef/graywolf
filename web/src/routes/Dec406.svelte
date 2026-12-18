<script>
  // 406 MHz beacons received from a dec406_scan decoder.
  import { onMount } from 'svelte';
  import { link } from 'svelte-spa-router';
  import Dec406App from '@dec406/Dec406App.svelte';

  let settings = $state(null);

  onMount(async () => {
    try {
      const response = await fetch('/api/dec406-settings', { credentials: 'same-origin' });
      settings = response.ok ? await response.json() : { enabled: false };
    } catch {
      settings = { enabled: false };
    }
  });
</script>

{#if settings && !settings.enabled}
  <p class="off">406 MHz reception is off. Turn it on in <a href="/preferences/406" use:link>Settings › 406 MHz</a>.</p>
{/if}
<Dec406App apiBase="/api/dec406" useHash={false} />

<style>
  .off { margin: 0 0 12px; padding: 10px 12px; border: 1px solid currentColor; border-radius: 6px; }
</style>
