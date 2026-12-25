<script>
  import { Box, Button, Input, Select } from '@chrissnell/chonky-ui';
  import { otaRequest } from '../lib/remote_actions/radioOta.js';

  let { ports = [] } = $props();
  let port = $state(sessionStorage.getItem('local-radio-port') || '');
  let current = $state(null);
  let initial = $state(null);
  let rx = $state('');
  let tx = $state('');
  let rxFrequency = $state();
  let txFrequency = $state();
  let rxCR = $state('');
  let txCR = $state('');
  const codingRates = [5,6,7,8].map(n => ({value:String(n),label:`4/${n}`}));
  const fullProfile = $derived(!!current?.rx_frequency_hz);
  const desired = $derived(fullProfile
    ? {rx_sf:Number(rx), tx_sf:Number(tx), rx_frequency_hz:Number(rxFrequency), tx_frequency_hz:Number(txFrequency), rx_cr:Number(rxCR), tx_cr:Number(txCR)}
    : {rx_sf:Number(rx), tx_sf:Number(tx)});
  const profileValid = $derived(!fullProfile ||
    [desired.rx_frequency_hz, desired.tx_frequency_hz].every(n => Number.isInteger(n) && n>=137000000 && n<=1020000000));
  // The firmware resets a closer transmit frequency at startup.
  const spacingValid = $derived(!fullProfile || desired.rx_frequency_hz === desired.tx_frequency_hz ||
    Math.abs(desired.rx_frequency_hz-desired.tx_frequency_hz) >= 125000);
  const differs = (a,b) => !!a && !!b && Object.keys(settings(a)).some(key => a[key] !== b[key]);
  function settings(profile) {
    const {rx_sf, tx_sf, rx_frequency_hz, tx_frequency_hz, rx_cr, tx_cr} = profile;
    return rx_frequency_hz
      ? {rx_sf, tx_sf, rx_frequency_hz, tx_frequency_hz, rx_cr, tx_cr}
      : {rx_sf, tx_sf};
  }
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
      if (!initial) initial = {...settings(result), ...JSON.parse(sessionStorage.getItem(storageKey) || '{}')};
      if (!result.rx_frequency_hz) initial = { rx_sf:initial.rx_sf, tx_sf:initial.tx_sf };
      if (want && !differs(initial,result)) sessionStorage.removeItem(storageKey);
      current = result;
      rx = String(result.rx_sf);
      tx = String(result.tx_sf);
      rxFrequency = result.rx_frequency_hz;
      txFrequency = result.tx_frequency_hz;
      rxCR = String(result.rx_cr ?? '');
      txCR = String(result.tx_cr ?? '');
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
      {#if fullProfile}
        <label for="local-radio-rx-freq">Receive frequency (Hz)</label>
        <Input id="local-radio-rx-freq" type="number" step="1" min="137000000" max="1020000000" bind:value={rxFrequency} disabled={busy} />
        <label for="local-radio-tx-freq">Transmit frequency (Hz)</label>
        <Input id="local-radio-tx-freq" type="number" step="1" min="137000000" max="1020000000" bind:value={txFrequency} disabled={busy} />
        <label for="local-radio-rx-cr">Receive coding rate</label>
        <Select id="local-radio-rx-cr" bind:value={rxCR} options={codingRates} disabled={busy} />
        <label for="local-radio-tx-cr">Transmit coding rate</label>
        <Select id="local-radio-tx-cr" bind:value={txCR} options={codingRates} disabled={busy} />
      {/if}
    {/if}
  </div>
  {#if profileValid && !spacingValid}
    <p class="hint" role="status">Receive and transmit frequencies must be equal or at least 125 kHz apart. The controller resets a closer transmit frequency at startup.</p>
  {/if}
  <div class="actions">
    <Button variant="secondary" disabled={!port || busy} onclick={() => exchange()}>Read radio</Button>
    {#if current}
      <Button disabled={busy || !profileValid || !spacingValid || !differs(desired,current)}
        onclick={() => exchange(desired)}>Save radio</Button>
      <Button variant="secondary" disabled={busy || !differs(initial,current)}
        onclick={() => exchange(settings(initial))}>Restore original settings</Button>
    {/if}
  </div>
  {#if current && !fullProfile}<p class="hint">This firmware exposes only SF. Update the iGate to edit frequencies and coding rates.</p>{/if}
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
