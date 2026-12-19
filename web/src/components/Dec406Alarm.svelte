<script>
  // The 406 MHz alarm over every page, while the 406 MHz module is on.
  import { onMount } from 'svelte';
  import { push } from 'svelte-spa-router';
  import AlarmBanner from '@dec406/AlarmBanner.svelte';

  let enabled = $state(false);

  // graywolf's themes ignore the system's light/dark preference: tell the
  // dec406 styles which one is shown, from the page background itself.
  function tellTheme() {
    const ctx = document.createElement('canvas').getContext('2d');
    if (!ctx) return;
    for (const el of [document.body, document.documentElement]) {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = getComputedStyle(el).backgroundColor;
      ctx.fillRect(0, 0, 1, 1);
      const [r, g, b, alpha] = ctx.getImageData(0, 0, 1, 1).data;
      if (alpha < 128) continue;
      const dark = 0.299 * r + 0.587 * g + 0.114 * b < 128;
      document.documentElement.setAttribute('data-dec406-theme', dark ? 'dark' : 'light');
      return;
    }
  }

  onMount(() => {
    tellTheme();
    const observer = new MutationObserver(() => setTimeout(tellTheme, 50));
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    return () => observer.disconnect();
  });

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
