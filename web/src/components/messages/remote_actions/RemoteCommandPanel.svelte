<script>
  import { Button, Input, toast } from '@chrissnell/chonky-ui';
  import RadioOtaModal from './RadioOtaModal.svelte';
  import RemoteCommandCredentialModal from './RemoteCommandCredentialModal.svelte';
  import RemoteConfigPanel from './RemoteConfigPanel.svelte';
  import RfTestPanel from './RfTestPanel.svelte';
  import { remoteCommandsApi } from '../../../lib/remote_actions/api.js';
  import { remoteActionsStore } from '../../../lib/remote_actions/store.svelte.js';
  import { refreshNow } from '../../../lib/messagesTransport.js';

  let { target, channel = 0 } = $props();
  let modalOpen = $state(false);
  let otaOpen = $state(false);
  let sending = $state('');
  // Set when queueing takes long: Graywolf is first asking the station for
  // its command counter (first command with this key).
  let syncing = $state(false);
  let command = $state('');
  $effect(() => { target; command = ''; });
  const credential = $derived(remoteActionsStore.commandCredFor(target));

  const controls = [
    { command: 'EM=ON', label: 'Eco mode on' },
    { command: 'EM=OFF', label: 'Eco mode off' },
    { command: 'TX=ON', label: 'TX on' },
    { command: 'TX=OFF', label: 'TX off', dangerous: true },
    { command: 'COMMIT', label: 'Save config' },
    { command: 'RESTART', label: 'Restart', dangerous: true },
  ];

  async function send(control) {
    if (!credential || sending) return;
    if (control.dangerous && !window.confirm(`Send ${control.command} to ${target}?`)) return;
    sending = control.command;
    const syncTimer = setTimeout(() => { syncing = true; }, 2000);
    try {
      const body = { command: control.command };
      if (channel) body.channel = channel;
      const { data, error } = await remoteCommandsApi.send(target, body);
      if (error) {
        toast(`Command failed: ${error.error ?? error.message ?? error}`, 'error');
        return;
      }
      await remoteActionsStore.loadCommandCreds();
      refreshNow();
      toast(`${control.command} queued . counter ${data?.counter ?? '?'}`, 'success');
    } finally {
      clearTimeout(syncTimer);
      syncing = false;
      sending = '';
    }
  }
</script>

<section class="remote-control">
  <div class="heading">
    <div>
      <h3>CA2RXU authenticated control</h3>
      {#if credential}
        <p>{credential.name} . counter {credential.last_counter}</p>
        <p>Signed identity: {credential.signed_target || target}</p>
      {:else}
        <p>No key installed for {target}</p>
      {/if}
    </div>
    <Button variant="ghost" size="sm" onclick={() => (modalOpen = true)}>
      {credential ? 'Key settings' : 'Install key'}
    </Button>
  </div>
  {#if credential}
    <Button variant="secondary" size="sm" onclick={() => otaOpen = true}>Update firmware over LoRa</Button>
    <div class="controls">
      {#each controls as control (control.command)}
        <Button
          variant={control.dangerous ? 'danger' : 'secondary'}
          size="sm"
          disabled={!!sending}
          onclick={() => send(control)}
        >{sending === control.command ? 'Queueing…' : control.label}</Button>
      {/each}
    </div>
    <form class="custom-command" onsubmit={(event) => {
      event.preventDefault();
      const value = command.trim();
      if (value) send({ command: value, dangerous: value.toUpperCase() === 'TX=OFF' });
    }}>
      <label for="rc-command">Authenticated command</label>
      <Input id="rc-command" bind:value={command} maxlength={41}
        placeholder="OTA=?" autocomplete="off" disabled={!!sending}
        aria-describedby="rc-command-help" />
      <Button type="submit" variant="secondary" size="sm" disabled={!!sending || !command.trim()}>Send signed command</Button>
      <p id="rc-command-help" class="note">Enter the command only, without a prefix. The iGate must support it. Graywolf signs it with this target's key and identity.</p>
    </form>
    <RemoteConfigPanel {target} {channel} disabled={!!sending} />
    <RfTestPanel {target} {channel} disabled={!!sending} />
    {#if sending && syncing}<p role="status" class="note">Synchronising the command counter with {target} before signing (first command with this key, up to 20 s)…</p>{/if}
    <p class="note">Queued means Graywolf accepted the APRS message. It does not prove that the remote command was applied.</p>
  {/if}
</section>

<RadioOtaModal bind:open={otaOpen} {target} {credential} />
<RemoteCommandCredentialModal bind:open={modalOpen} {target} {credential} />

<style>
  .remote-control { display: flex; flex-direction: column; gap: 10px; padding: 12px; margin-bottom: 12px; border: 1px solid var(--color-border); border-radius: var(--radius); background: var(--color-surface-raised, var(--color-surface)); }
  .heading { display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; }
  h3 { margin: 0; font-size: 13px; text-transform: uppercase; letter-spacing: 0.05em; }
  .heading p, .note { margin: 3px 0 0; font-size: 11px; color: var(--color-text-muted); }
  .custom-command { display: flex; flex-direction: column; gap: 6px; }
  .custom-command label { font-size: 12px; }
  .controls { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; }
</style>
