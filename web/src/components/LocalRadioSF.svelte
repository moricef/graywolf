<script>
  import { Box, Button, Select } from '@chrissnell/chonky-ui';
  import { otaRequest } from '../lib/remote_actions/radioOta.js';

  let { ports = [] } = $props();
  let port = $state(sessionStorage.getItem('local-radio-port') || '');
  let current = $state(null);
  let initial = $state(null);
  let rx = $state('');
  let tx = $state('');
  let busy = $state(false);
  let notice = $state('');
  let error = $state('');
  const choices = $derived(current ? Array.from({length: current.max_sf-current.min_sf+1}, (_, i) => {
    const n = String(current.min_sf+i);
    return {value:n,label:'SF'+n};
  }) : []);

  function selectPort(value) {
    port = value;
    sessionStorage.setItem('local-radio-port',value);
    current = null;
    initial = null;
    error = '';
    notice = '';
  }

  async function exchange(want) {
    if (!port || busy) return;
    busy = true;
    notice = '';
    error = '';
    try {
      const storageKey = 'local-radio-original:'+port;
      if (want && initial) sessionStorage.setItem(storageKey,JSON.stringify(initial));
      const result = await otaRequest('/tnc2/local-radio', {
        method:'POST', body:{port,...want}, timeoutMs:75000,
      });
      if (!initial) initial = JSON.parse(sessionStorage.getItem(storageKey) || 'null') || result;
      if (want && result.rx_sf===initial.rx_sf && result.tx_sf===initial.tx_sf) sessionStorage.removeItem(storageKey);
      current = result;
      rx = String(result.rx_sf);
      tx = String(result.tx_sf);
      if (want) notice = 'Saved and read back from the radio.';
    } catch (e) {
      error = e.message;
    } finally { busy = false; }
  }
</script>

<Box title="Local radio">
  <p class="hint">Use the iGate USB console. Saving restarts the controller. TNC2 over TCP reconnects after startup.</p>
  <div class="fields">
    <label for="local-radio-usb">Controller USB port</label>
    <Select id="local-radio-usb" value={port} onValueChange={selectPort} disabled={busy}
      options={[{ value: '', label: 'Choose a detected port…' }, ...ports.map((p) => ({
        value:p.path, label:`${p.path} · ${p.description || p.name || 'Serial port'}${p.serial_number ? ` · ${p.serial_number}` : ''}`,
      }))]} />
    {#if current}
      <label for="local-radio-rx">Receive spreading factor</label>
      <Select id="local-radio-rx" bind:value={rx} options={choices} disabled={busy} />
      <label for="local-radio-tx">Transmit spreading factor</label>
      <Select id="local-radio-tx" bind:value={tx} options={choices} disabled={busy} />
    {/if}
  </div>
  <div class="actions">
    <Button variant="secondary" disabled={!port || busy} onclick={() => exchange()}>Read radio</Button>
    {#if current}
      <Button disabled={busy || (Number(rx)===current.rx_sf && Number(tx)===current.tx_sf)}
        onclick={() => exchange({rx_sf:Number(rx),tx_sf:Number(tx)})}>Save SF</Button>
      <Button variant="secondary" disabled={busy || (initial.rx_sf===current.rx_sf && initial.tx_sf===current.tx_sf)}
        onclick={() => exchange({rx_sf:initial.rx_sf,tx_sf:initial.tx_sf})}>Restore RX SF{initial.rx_sf} / TX SF{initial.tx_sf}</Button>
    {/if}
  </div>
  {#if busy}<p role="status">Waiting for the USB console…</p>{/if}
  {#if notice}<p role="status">{notice}</p>{/if}
  {#if error}<p role="alert">{error}</p>{/if}
</Box>

<style>
  .fields { display:grid; grid-template-columns:minmax(140px,220px) minmax(0,1fr); gap:10px 18px; align-items:center; }
  .actions { display:flex; flex-wrap:wrap; gap:12px; margin-top:12px; }
  label,.hint { color:var(--text-muted); font-size:13px; }
  .hint { margin:0 0 12px; }
  [role="alert"] { color:var(--color-danger,#ff6b6b); }
  @media (max-width:600px) { .fields { grid-template-columns:1fr; gap:6px; } }
</style>
