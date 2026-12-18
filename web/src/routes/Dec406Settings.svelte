<script>
  import { onMount } from 'svelte';
  import { Box, Button, Input } from '@chrissnell/chonky-ui';
  import PageHeader from '../components/PageHeader.svelte';

  let enabled = $state(false);
  let udpAddr = $state('127.0.0.1:4060');
  let status = $state(null);
  let loading = $state(true);
  let saving = $state(false);
  let error = $state('');
  let saved = $state(false);

  onMount(load);

  async function load() {
    try {
      const response = await fetch('/api/dec406-settings', { credentials: 'same-origin' });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      show(await response.json());
      error = '';
    } catch (err) {
      error = `Unable to load the 406 MHz settings: ${err?.message || err}`;
    } finally {
      loading = false;
    }
  }

  function show(body) {
    status = body;
    enabled = body.enabled;
    udpAddr = body.udp_addr;
  }

  async function save() {
    saving = true;
    saved = false;
    try {
      const response = await fetch('/api/dec406-settings', {
        method: 'PUT',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled, udp_addr: udpAddr.trim() }),
      });
      if (!response.ok) throw new Error((await response.text()) || `HTTP ${response.status}`);
      show(await response.json());
      error = '';
      saved = true;
    } catch (err) {
      error = `Unable to save the 406 MHz settings: ${err?.message || err}`;
    } finally {
      saving = false;
    }
  }
</script>

<PageHeader title="406 MHz" subtitle="COSPAS-SARSAT beacons decoded by dec406" />

{#if error}<div class="error" role="alert">{error}</div>{/if}

<Box title="Reception">
  <form class="config" onsubmit={(event) => { event.preventDefault(); save(); }}>
    <label class="check">
      <input type="checkbox" bind:checked={enabled} disabled={loading} />
      Receive 406 MHz beacons from dec406
    </label>
    <label for="dec406-udp">UDP address</label>
    <Input id="dec406-udp" bind:value={udpAddr} disabled={loading} placeholder="127.0.0.1:4060" />
    <div class="actions">
      <Button variant="primary" type="submit" disabled={loading || saving}>{saving ? 'Saving…' : 'Save'}</Button>
    </div>
    {#if saved}<p class="saved">Saved and applied.</p>{/if}
  </form>
</Box>

<Box title="Status">
  {#if !status?.enabled}
    <p class="hint">Off.</p>
  {:else if status.listening}
    <p class="healthy">Listening on {status.udp_addr}.</p>
  {:else}
    <p class="failed">Not listening on {status.udp_addr}: {status.error}</p>
  {/if}
  <p class="hint">Start the decoder with:</p>
  <pre>dec406_scan 406.0M 406.1M --station NAME --json udp://{udpAddr.trim() || '127.0.0.1:4060'}</pre>
  <p class="hint">The beacons then appear on the 406 MHz page.</p>
</Box>

<style>
  .config { display: grid; gap: 8px; max-width: 420px; }
  .check { display: flex; align-items: center; gap: 8px; }
  .actions { display: flex; justify-content: flex-end; }
  .hint, .saved { margin: 4px 0 0; font-size: 13px; color: var(--text-muted); }
  .saved, .healthy { color: #2fbf71; }
  .failed { color: var(--color-danger, #ff6b6b); }
  .error { margin-bottom: 12px; padding: 10px 12px; color: var(--color-danger, #ff6b6b); border: 1px solid currentColor; border-radius: 6px; }
  pre { margin: 6px 0; padding: 8px 10px; overflow-x: auto; font-size: 13px; border: 1px solid var(--border-subtle, rgba(255,255,255,.12)); border-radius: 6px; }
</style>
