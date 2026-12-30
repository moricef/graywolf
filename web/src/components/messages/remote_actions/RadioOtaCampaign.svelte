<script>
  import { Button } from '@chrissnell/chonky-ui';
  import { otaRequest, campaignText, campaignStepText, campaignGroupText } from '../../../lib/remote_actions/radioOta.js';
  // refreshKey changes when the window above adds an update.
  let { refreshKey = 0 } = $props();
  let campaign = $state(null), err = $state(''), busy = $state(false);
  let shown = $state(false), from = $state(''), to = $state(''), broadcast = $state(false), cascade = $state(false);
  const running = $derived(campaign?.state === 'running');
  const updating = $derived(!!campaign?.steps.some(step => step.state === 'running'));
  const sending = $derived(campaign?.group?.state === 'running');
  const left = $derived(!!campaign?.steps.some(step => step.state === 'pending' || step.state === 'failed'));

  $effect(() => {
    refreshKey;
    const requests = new AbortController();
    const read = async () => {
      try { campaign = await otaRequest('/radio-ota-campaign', {signal:requests.signal}); }
      catch (e) { if (e.name !== 'AbortError') err = e.message; }
    };
    read();
    if (refreshKey) shown = true;
    const timer = setInterval(read, 3000);
    return () => { clearInterval(timer); requests.abort(); };
  });
  async function send(path, method = 'POST') {
    if (busy) return;
    busy = true; err = '';
    try { campaign = await otaRequest(`/radio-ota-campaign${path}`, {method}); }
    catch (e) { err = e.message; }
    finally { busy = false; }
  }
  function start() {
    const names = campaign.steps.filter(step => step.state !== 'succeeded').map(step => `${step.target} (${step.expected_version})`);
    if (!window.confirm(`Update these stations one after the other?\n${names.join('\n')}\nEach station and its relays leave APRS service during their own update. The first update that is not confirmed stops the campaign.`)) return;
    send(`/start?${new URLSearchParams({from, to, broadcast:String(broadcast), cascade:String(cascade)})}`);
  }
  function remove() {
    if (window.confirm('Remove this campaign and the firmware files it kept? The stations are not changed.')) send('', 'DELETE');
  }
</script>

{#if campaign}
  <details class="campaign" bind:open={shown}>
    <summary>Campaign: {campaignText(campaign)}</summary>
    <ol>
      {#each campaign.steps as step}<li>{campaignStepText(step)}</li>{/each}
    </ol>
    {#if campaign.group}<p role="status">{campaignGroupText(campaign.group)}</p>{/if}
    {#if campaign.error}<p role="alert">{campaign.error}</p>{/if}
    {#if !running && left}
      <div class="hours">
        <label for="ota-campaign-from">Start updates from (optional)</label>
        <input id="ota-campaign-from" type="time" bind:value={from} />
        <label for="ota-campaign-to">until</label>
        <input id="ota-campaign-to" type="time" bind:value={to} />
      </div>
      <label><input type="checkbox" bind:checked={broadcast} />Send an image once to the stations that take the same one</label>
      <details class="help"><summary>?</summary><p>For up to four stations heard directly by the controller, with firmware OTA2.8 or later and the same OTA radio settings. They all leave APRS service during the shared transfer. Each one is then activated and confirmed on its own; a station that missed part of the image receives the rest at that moment.</p></details>
      <label><input type="checkbox" bind:checked={cascade} />Update station by station: each relay then sends the image to the station behind it</label>
      <details class="help"><summary>?</summary><p>Graywolf updates the relays first, then the stations behind them, whatever the order above. When the relay next to a station holds the same image, installed or kept in its image depot, that relay sends it from its own flash instead of repeating it from Graywolf. Each relay needs a control key in Graywolf and firmware OTA2.14 or later. The first update that is not confirmed stops the campaign.</p></details>
    {:else if running && campaign.from}<p>Updates start between {campaign.from} and {campaign.to}, Graywolf local time.</p>{/if}
    <div class="buttons">
      {#if !running && left}<Button onclick={start} disabled={busy || updating || sending}>{campaign.state === 'draft' ? 'Start campaign' : 'Resume campaign'}</Button>{/if}
      {#if running}<Button variant="secondary" onclick={() => send('/pause')} disabled={busy}>Pause after this update</Button>{/if}
      {#if updating || sending}<Button variant="secondary" onclick={() => send('/pause?now=true')} disabled={busy}>Pause now</Button>{/if}
      {#if !running && !updating && !sending}<Button variant="secondary" onclick={remove} disabled={busy}>Remove campaign</Button>{/if}
    </div>
    {#if err}<p role="alert">{err}</p>{/if}
  </details>
{/if}

<style>
  .campaign { margin-top: 0.75rem; }
  .hours, .buttons { display: flex; flex-wrap: wrap; align-items: center; gap: 0.5rem; margin: 0.5rem 0; }
</style>
