<script>
  // Transmission test of a CA2RXU iGate: short bursts on its usual
  // radio setting or another one, to find out whether it disturbs other equipment on the site.
  import { Button, Input, toast } from '@chrissnell/chonky-ui';
  import { remoteCommandsApi } from '../../../lib/remote_actions/api.js';
  import { remoteActionsStore } from '../../../lib/remote_actions/store.svelte.js';
  import { refreshNow } from '../../../lib/messagesTransport.js';
  import { messages } from '../../../lib/messagesStore.svelte.js';
  import { RF_TEST_LIMITS, RF_TEST_BANDWIDTHS, RF_TEST_SFS, RF_TEST_SAFE_OFF, burstCommand, rfTestState, secondsLeft } from '../../../lib/remote_actions/rfTest.js';

  let { target, channel = 0, disabled = false } = $props();
  let on = $state(String(RF_TEST_LIMITS.on.initial));
  let off = $state(String(RF_TEST_LIMITS.off.initial));
  let total = $state(String(RF_TEST_LIMITS.total.initial));
  let custom = $state(false);
  let mhz = $state('');
  let bandwidth = $state('125');
  let sf = $state('12');
  let sending = $state(false);
  let now = $state(Date.now());

  $effect(() => {
    const timer = setInterval(() => { now = Date.now(); }, 1000);
    return () => clearInterval(timer);
  });

  const conversation = $derived([...messages.messageById.values()]
    .filter((m) => String(m.thread_key).toUpperCase() === String(target).toUpperCase()));
  const test = $derived(rfTestState(conversation, now));
  const left = $derived(secondsLeft(test, now));
  const active = $derived(['running', 'stop-requested'].includes(test.phase));

  async function send(command) {
    if (sending) return;
    sending = true;
    try {
      const body = { command };
      if (channel) body.channel = channel;
      const { error } = await remoteCommandsApi.send(target, body);
      if (error) toast(`${command} failed: ${error.error ?? error.message ?? error}`, 'error');
    } finally {
      await remoteActionsStore.loadCommandCreds();
      refreshNow();
      sending = false;
    }
  }

  function start() {
    let command;
    try { command = burstCommand(on, off, total, custom ? { mhz, bandwidth, sf } : null); }
    catch (err) { toast(err.message, 'error'); return; }
    if (!window.confirm(`${target} will transmit at its usual power on ${custom ? `${mhz} MHz, ${RF_TEST_BANDWIDTHS.find((b) => b.value === bandwidth)?.label}, SF${sf}` : 'its usual frequency'}: bursts of ${on} s, ${off} s of silence, ${total} s in total.\n\n${Number(off) < RF_TEST_SAFE_OFF ? `With silences this short, Stop may never reach it: the test then ends only after ${total} s, or on site.\n\n` : ''}It relays nothing during the test. Start?`)) return;
    send(command);
  }
</script>

<section class="rf-test">
  <h4>RF test</h4>
  <div class="durations">
    <label>Burst (s)<Input bind:value={on} inputmode="numeric" autocomplete="off" disabled={sending || disabled || active} /></label>
    <label>Silence (s)<Input bind:value={off} inputmode="numeric" autocomplete="off" disabled={sending || disabled || active} /></label>
    <label>Total (s)<Input bind:value={total} inputmode="numeric" autocomplete="off" disabled={sending || disabled || active} /></label>
  </div>
  <label class="check"><input type="checkbox" bind:checked={custom} disabled={sending || disabled || active} /> Other radio setting than the usual one</label>
  {#if custom}
    <div class="durations">
      <label>Frequency (MHz)<Input bind:value={mhz} placeholder="433.775" inputmode="decimal" autocomplete="off" disabled={sending || disabled || active} /></label>
      <label>Bandwidth
        <select bind:value={bandwidth} disabled={sending || disabled || active}>
          {#each RF_TEST_BANDWIDTHS as b (b.value)}<option value={b.value}>{b.label}</option>{/each}
        </select>
      </label>
      <label>SF
        <select bind:value={sf} disabled={sending || disabled || active}>
          {#each RF_TEST_SFS as n (n)}<option value={String(n)}>SF{n}</option>{/each}
        </select>
      </label>
    </div>
  {/if}
  <div class="buttons">
    <Button variant="danger" size="sm" disabled={sending || disabled || active} onclick={start}>Start test</Button>
    <!-- Always available: the state shown here can lag behind the station. -->
    <Button variant="secondary" size="sm" disabled={sending} onclick={() => send('TEST=STOP')}>Stop test</Button>
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={() => send('TEST=?')}>Status</Button>
  </div>
  <p class="state" role="status">
    {#if test.phase === 'start-requested'}Start requested, no answer from {target} yet.
    {:else if test.phase === 'running'}Test running{left ? `, ends within ${left} s` : ''}.{test.noStop ? ' The silences are too short for Stop to reach it.' : ''}
    {:else if test.phase === 'stop-requested'}Stop requested, not confirmed by {target}. Graywolf sends it again until it is acknowledged.{left ? ` The test ends by itself within ${left} s.` : ''}
    {:else if test.phase === 'stopped'}Stop confirmed by {target}.
    {:else if test.phase === 'not-running'}{target} answers that no test is running.
    {:else if test.phase === 'ended'}Test ended.
    {:else if test.phase === 'refused'}Refused: {test.text}
    {:else}No test started from this conversation.{/if}
  </p>
  <p class="note">The station hears Stop only during a silence long enough for the command (10 s in SF12). It ends the test by itself, after 300 s at most, even if the link is lost, and goes back to its usual radio setting.</p>
</section>

<style>
  .rf-test { display: flex; flex-direction: column; gap: 6px; padding-top: 8px; border-top: 1px solid var(--color-border); }
  h4 { margin: 0; font-size: 12px; text-transform: uppercase; letter-spacing: 0.05em; }
  label { display: flex; flex-direction: column; gap: 3px; font-size: 12px; }
  .durations, .buttons { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 6px; }
  label.check { flex-direction: row; align-items: center; gap: 6px; }
  select { font: inherit; padding: 4px 6px; border: 1px solid var(--color-border); border-radius: var(--radius); background: var(--color-surface); color: inherit; }
  .state { margin: 0; font-size: 12px; }
  .note { margin: 0; font-size: 11px; color: var(--color-text-muted); }
</style>
