<script>
  // Remote settings of a CA2RXU iGate: every WebUI setting the firmware
  // exposes through CFG=, sent as signed commands over LoRa.
  import { Button, Input, toast } from '@chrissnell/chonky-ui';
  import { remoteCommandsApi } from '../../../lib/remote_actions/api.js';
  import { remoteActionsStore } from '../../../lib/remote_actions/store.svelte.js';
  import { refreshNow } from '../../../lib/messagesTransport.js';
  import { messages } from '../../../lib/messagesStore.svelte.js';
  import { REMOTE_SETTINGS, REMOTE_SECTIONS, findSetting, readCommand, setCommands, signingKeyCommands, answerValue, valueText, settingsState, firmwareVersion, acceptsSigningKey } from '../../../lib/remote_actions/remoteConfig.js';
  import { otaRequest } from '../../../lib/remote_actions/radioOta.js';
  import { getMessage, sendMessage } from '../../../api/messages.js';

  let { target, channel = 0, disabled = false } = $props();
  let section = $state(REMOTE_SECTIONS[0]);
  let name = $state(REMOTE_SETTINGS[0].name);
  let value = $state('');
  let checked = $state(false);
  let sending = $state(false);
  let keySlot = $state('1');
  let checkingFirmware = $state(false);
  // Why the signing key was not sent, with the station it concerns.
  let keyProblem = $state({ target: '', text: '' });
  const inSection = $derived(REMOTE_SETTINGS.filter((s) => s.section === section));
  const setting = $derived(findSetting(name));
  $effect(() => { target; name; value = ''; checked = false; });
  $effect(() => { if (!inSection.some((s) => s.name === name)) name = inSection[0].name; });

  // Last answer of the station about this setting (or a CFG / KEY status),
  // taken from the messages already received in this conversation.
  const answer = $derived.by(() => {
    let best = null;
    for (const m of messages.messageById.values()) {
      if (m.direction !== 'in' || String(m.thread_key).toUpperCase() !== String(target).toUpperCase()) continue;
      const text = String(m.text ?? '');
      const lower = text.toLowerCase();
      if (!lower.startsWith(setting.name.toLowerCase()) && !/^(cfg |key |new config)/i.test(text)) continue;
      if (!best || m.id > best.id) best = m;
    }
    return best;
  });
  const answerText = $derived(answer ? String(answer.text).replace(/\s*\*[a-z]{2}\*\s*$/, '') : '');
  const currentValue = $derived(answer ? answerValue(setting, answer.text) : null);
  const currentLabel = $derived.by(() => {
    if (currentValue === null) return '';
    const option = setting.options?.find((o) => String(o.value) === currentValue);
    if (option) return option.label;
    if (setting.kind === 'bool') return currentValue === '1' ? 'On' : 'Off';
    return currentValue;
  });

  const pending = $derived(settingsState([...messages.messageById.values()]
    .filter((m) => String(m.thread_key).toUpperCase() === String(target).toUpperCase())));

  // Fill the field with the value the station reported.
  $effect(() => {
    if (currentValue === null) return;
    value = currentValue;
    checked = currentValue === '1';
  });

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

  // Several commands (a long text, a key) must reach the station in order:
  // the next one is queued only once the station has acknowledged the
  // previous one, as Graywolf's send queue does not keep the order.
  async function queue(commands, dangerous) {
    if (sending || disabled) return;
    if (dangerous && !window.confirm(`${setting.label}: this changes the radio link of ${target}.\n\nThe new value is written by Save config and used after Restart. Then press "Confirm radio change" within 10 minutes, on the new radio settings, or the station goes back to its previous configuration.`)) return;
    sending = true;
    try {
      for (const [index, command] of commands.entries()) {
        const body = { command };
        if (channel) body.channel = channel;
        const { data, error } = await remoteCommandsApi.send(target, body);
        if (error) {
          toast(`${command} failed: ${error.error ?? error.message ?? error}`, 'error');
          return;
        }
        if (index < commands.length - 1) {
          toast(`Part ${index + 1} of ${commands.length} queued`, 'success');
          const id = data?.message?.id;
          if (!id || !(await waitForAck(id))) {
            toast(`Part ${index + 1} not acknowledged by ${target}: remaining parts not sent`, 'error');
            return;
          }
        } else {
          toast(`Sent to ${target} . counter ${data?.counter ?? '?'}`, 'success');
        }
      }
    } finally {
      await remoteActionsStore.loadCommandCreds();
      refreshNow();
      sending = false;
    }
  }

  function write() {
    const text = setting.kind === 'bool' && !setting.options ? valueText(setting, checked) : valueText(setting, value);
    if (setting.kind !== 'text' && setting.kind !== 'bool' && text.trim() === '') { toast('Enter a value', 'error'); return; }
    try {
      queue(setCommands(setting, text), !!setting.link);
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  // Latest version the station reported in this conversation, after message id.
  function reportedFirmware(station, after = 0) {
    let best = null;
    for (const m of messages.messageById.values()) {
      if (m.direction !== 'in' || m.id <= after || m.id <= (best?.id ?? 0)) continue;
      if (String(m.thread_key).toUpperCase() !== station.toUpperCase()) continue;
      const firmware = firmwareVersion(m.text);
      if (firmware) best = { id: m.id, firmware };
    }
    return best?.firmware ?? null;
  }

  // A version already seen is enough when it accepts the key; otherwise the
  // station is asked again, as it may have been updated since.
  async function readFirmware(station) {
    const known = reportedFirmware(station);
    if (acceptsSigningKey(known)) return known;
    const body = { to: station, text: '?APRSV' };
    if (channel) body.channel = channel;
    const sent = await sendMessage(body);
    refreshNow();
    const deadline = Date.now() + 90000;
    while (Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 1000));
      const firmware = reportedFirmware(station, sent.id);
      if (firmware) return firmware;
    }
    return null;
  }

  async function installKey() {
    let signing;
    try { signing = await otaRequest('/radio-ota-signing-key'); }
    catch (err) { toast(`Signing key: ${err.message ?? err}`, 'error'); return; }
    if (!signing?.present) { toast('Create the operator signing key in "Update firmware over LoRa" first', 'error'); return; }
    let commands;
    try { commands = signingKeyCommands(Number(keySlot), Number(signing.key_id), signing.public_key); }
    catch (err) { toast(err.message, 'error'); return; }
    if (!window.confirm(`Install operator signing key ${signing.key_id} (fingerprint ${signing.fingerprint}) in slot ${keySlot} of ${target}?\nA key already in this slot is replaced.`)) return;
    const station = String(target);
    let firmware;
    sending = checkingFirmware = true;
    keyProblem = { target: station, text: '' };
    try { firmware = await readFirmware(station); }
    catch (err) { keyProblem = { target: station, text: `${station}: firmware version not read (${err.message ?? err}). Key not sent.` }; return; }
    finally { sending = checkingFirmware = false; }
    if (station !== String(target)) return; // another conversation was opened meanwhile
    if (!firmware) {
      keyProblem = { target: station, text: `${station} did not answer ?APRSV. Key not sent.` };
      return;
    }
    if (!acceptsSigningKey(firmware)) {
      keyProblem = { target: station, text: `${station} runs ${firmware.version}, too old to receive the key over LoRa. First update it to 4.0.2RXT-OTA2.4 or later with "Update firmware over LoRa", "Send unsigned" ticked. Key not sent.` };
      return;
    }
    queue(commands, false);
  }
</script>

<section class="remote-config">
  <h4>Remote settings</h4>
  <div class="pick">
    <label>Section
      <select bind:value={section} disabled={sending || disabled}>
        {#each REMOTE_SECTIONS as s (s)}<option value={s}>{s}</option>{/each}
      </select>
    </label>
    <label>Setting
      <select bind:value={name} disabled={sending || disabled}>
        {#each inSection as s (s.name)}<option value={s.name}>{s.label}{s.link ? ' (radio link)' : ''}</option>{/each}
      </select>
    </label>
  </div>

  <p class="current">
    {#if currentValue !== null}Station value: <strong>{currentLabel}</strong>{:else if answerText}Last answer: {answerText}{:else}Press Read to get the station value.{/if}
  </p>

  <label class="value">New value
    {#if setting.options}
      <select bind:value disabled={sending || disabled}>
        <option value="" disabled>Choose…</option>
        {#each setting.options as o (o.value)}<option value={String(o.value)}>{o.label}</option>{/each}
      </select>
    {:else if setting.kind === 'bool'}
      <span class="check"><input type="checkbox" bind:checked disabled={sending || disabled} /> {checked ? 'On' : 'Off'}</span>
    {:else}
      <Input bind:value placeholder={setting.kind === 'text' ? `Up to ${setting.maxLength} characters` : `${setting.min} to ${setting.max}`} autocomplete="off" disabled={sending || disabled} />
    {/if}
  </label>

  <div class="buttons">
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={() => queue([readCommand(setting.name)], false)}>Read</Button>
    <Button variant={setting.link ? 'danger' : 'secondary'} size="sm" disabled={sending || disabled} onclick={write}>{sending ? 'Sending…' : 'Set'}</Button>
    <Button variant="secondary" size="sm" disabled={sending || disabled || !pending.confirm} onclick={() => queue(['CFG=CONFIRM'], false)}>Confirm radio change</Button>
  </div>
  {#if pending.unsaved.length}
    <p class="unsaved" role="status">Not saved yet: {pending.unsaved.join(', ')}. Press Save config, or the change is lost at the next restart.</p>
  {/if}
  {#if pending.confirm}
    <p class="unsaved" role="status">Radio change saved: press Restart if not done yet, then Confirm radio change within 10 minutes.</p>
  {/if}
  <p class="note">Set changes the value in the station memory at once (radio link settings: after Restart). Save config keeps it after a restart; until then, the station's own web page still shows the old value. Confirm radio change is only for radio link settings.</p>

  <div class="key-row">
    <span>Operator signing key, slot</span>
    <select bind:value={keySlot} disabled={sending || disabled}>
      <option value="1">1</option>
      <option value="2">2</option>
    </select>
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={installKey}>{checkingFirmware ? 'Reading version…' : 'Install signing key'}</Button>
    <Button variant="secondary" size="sm" disabled={sending || disabled} onclick={() => queue(['KEY=?'], false)}>Read keys</Button>
  </div>
  {#if keyProblem.text && keyProblem.target === String(target)}
    <p class="unsaved" role="alert">{keyProblem.text}</p>
  {/if}
</section>

<style>
  .remote-config { display: flex; flex-direction: column; gap: 6px; padding-top: 8px; border-top: 1px solid var(--color-border); }
  h4 { margin: 0; font-size: 12px; text-transform: uppercase; letter-spacing: 0.05em; }
  label { display: flex; flex-direction: column; gap: 3px; font-size: 12px; }
  .pick { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 2fr); gap: 6px; }
  select { font: inherit; padding: 4px 6px; border: 1px solid var(--color-border); border-radius: var(--radius); background: var(--color-surface); color: inherit; }
  .check { display: flex; align-items: center; gap: 6px; }
  .current { margin: 0; font-size: 12px; }
  .buttons { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 6px; }
  .key-row { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: 12px; }
  .unsaved { margin: 0; font-size: 12px; font-weight: 600; color: var(--color-warning, #d08700); }
  .note { margin: 0; font-size: 11px; color: var(--color-text-muted); }
</style>
