<script>
  // Remote settings of a CA2RXU iGate: every WebUI setting the firmware
  // exposes through CFG=, sent as signed commands over LoRa.
  import { Button, Input, toast } from '@chrissnell/chonky-ui';
  import { remoteCommandsApi } from '../../../lib/remote_actions/api.js';
  import { remoteActionsStore } from '../../../lib/remote_actions/store.svelte.js';
  import { refreshNow } from '../../../lib/messagesTransport.js';
  import { REMOTE_SETTINGS, findSetting, readCommand, setCommands, signingKeyCommands } from '../../../lib/remote_actions/remoteConfig.js';
  import { otaRequest } from '../../../lib/remote_actions/radioOta.js';
  import { getMessage } from '../../../api/messages.js';

  let { target, channel = 0, disabled = false } = $props();
  let name = $state(REMOTE_SETTINGS[0].name);
  let value = $state('');
  let sending = $state(false);
  let keySlot = $state('1');
  const setting = $derived(findSetting(name));
  $effect(() => { target; value = ''; });

  // Several commands (a long text, a key) must reach the station in order:
  // the next one is queued only once the station has acknowledged the
  // previous one, as Graywolf's send queue does not keep the order.
  async function waitForAck(id) {
    const deadline = Date.now() + 180000;
    while (Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 2000));
      let status;
      try { status = (await getMessage(id))?.status; } catch { continue; }
      if (status === 'acked') return true;
      if (['rejected', 'timeout', 'failed'].includes(status)) return false;
    }
    return false;
  }

  async function queue(commands, dangerous) {
    if (sending || disabled) return;
    if (dangerous && !window.confirm(`${commands.join('\n')}\n\nThis changes the radio link of ${target}. After COMMIT and RESTART, send "Confirm radio change" on the new settings within 10 minutes, or the station restores its previous configuration.`)) return;
    sending = true;
    try {
      for (const command of commands) {
        const body = { command };
        if (channel) body.channel = channel;
        const { data, error } = await remoteCommandsApi.send(target, body);
        if (error) {
          toast(`${command} failed: ${error.error ?? error.message ?? error}`, 'error');
          return;
        }
        toast(`${command} queued . counter ${data?.counter ?? '?'}`, 'success');
        if (commands.length > 1 && command !== commands[commands.length - 1]) {
          const id = data?.message?.id;
          if (!id || !(await waitForAck(id))) {
            toast(`${command} not acknowledged by ${target}: remaining parts not sent`, 'error');
            return;
          }
        }
      }
    } finally {
      await remoteActionsStore.loadCommandCreds();
      refreshNow();
      sending = false;
    }
  }

  async function installKey() {
    let signing;
    try { signing = await otaRequest('/radio-ota-signing-key'); }
    catch (err) { toast(`Signing key: ${err.message ?? err}`, 'error'); return; }
    if (!signing?.present) { toast('Create the operator signing key in "Update firmware over LoRa" first', 'error'); return; }
    let commands;
    try { commands = signingKeyCommands(Number(keySlot), Number(signing.key_id), signing.public_key); }
    catch (err) { toast(err.message, 'error'); return; }
    if (!window.confirm(`Install operator signing key ${signing.key_id} (fingerprint ${signing.fingerprint}) in slot ${keySlot} of ${target}?\nThe slot must be empty: a key already present can only be changed locally.`)) return;
    queue(commands, false);
  }

  function write() {
    try {
      queue(setCommands(setting, value), !!setting.link);
    } catch (err) {
      toast(err.message, 'error');
    }
  }
</script>

<section class="remote-config">
  <h4>Remote settings</h4>
  <label for="rc-setting">Setting</label>
  <select id="rc-setting" bind:value={name} disabled={sending || disabled}>
    {#each REMOTE_SETTINGS as s (s.name)}
      <option value={s.name}>{s.name}{s.link ? ' (radio link)' : ''}</option>
    {/each}
  </select>
  <p class="note">
    {#if setting.kind === 'bool'}0 = off, 1 = on{:else if setting.kind === 'text'}Text, up to {setting.maxLength} characters; long values are sent in several messages{:else}From {setting.min} to {setting.max}{/if}
  </p>
  <Input bind:value placeholder="New value" autocomplete="off" disabled={sending || disabled} />
  <div class="buttons">
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={() => queue([readCommand(setting.name)], false)}>Read</Button>
    <Button variant={setting.link ? 'danger' : 'secondary'} size="sm" disabled={sending || disabled} onclick={write}>Set</Button>
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={() => queue(['CFG=CONFIRM'], false)}>Confirm radio change</Button>
  </div>
  <div class="key-row">
    <label for="rc-key-slot">Operator signing key slot</label>
    <select id="rc-key-slot" bind:value={keySlot} disabled={sending || disabled}>
      <option value="1">1</option>
      <option value="2">2</option>
    </select>
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={installKey}>Install signing key</Button>
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={() => queue(['KEY=?'], false)}>Read keys</Button>
  </div>
  <p class="note">Set changes the value in memory. Save config writes it; Restart applies settings read at boot. The answers arrive in this conversation.</p>
</section>

<style>
  .remote-config { display: flex; flex-direction: column; gap: 6px; padding-top: 8px; border-top: 1px solid var(--color-border); }
  h4 { margin: 0; font-size: 12px; text-transform: uppercase; letter-spacing: 0.05em; }
  label { font-size: 12px; }
  select { font: inherit; padding: 4px 6px; border: 1px solid var(--color-border); border-radius: var(--radius); background: var(--color-surface); color: inherit; }
  .key-row { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
  .buttons { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 6px; }
  .note { margin: 0; font-size: 11px; color: var(--color-text-muted); }
</style>
