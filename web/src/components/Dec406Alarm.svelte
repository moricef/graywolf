<script>
  // The 406 MHz alarm over every page, while the 406 MHz module is on.
  import { onMount } from 'svelte';
  import { push } from 'svelte-spa-router';
  import AlarmBanner from '@dec406/AlarmBanner.svelte';

  let enabled = $state(false);

  onMount(async () => {
    try {
      const response = await fetch('/api/dec406-settings', { credentials: 'same-origin' });
      enabled = response.ok && (await response.json()).enabled;
    } catch {
      enabled = false;
    }
  });
</script>

{#if enabled}
  <div class="dec406-alarm">
    <AlarmBanner apiBase="/api/dec406" onopen={(hex) => push(`/406?hex=${encodeURIComponent(hex)}`)} />
  </div>
{/if}

<style>
  .dec406-alarm {
    position: fixed;
    top: 8px;
    left: 50%;
    transform: translateX(-50%);
    z-index: 2000;
    width: min(960px, calc(100vw - 24px));
    pointer-events: none;
  }
  .dec406-alarm :global(.alerts) { pointer-events: auto; margin: 0 0 6px; }
</style>
