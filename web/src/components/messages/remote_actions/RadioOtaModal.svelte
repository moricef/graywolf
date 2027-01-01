<script>
  import { keyLengthText, keyLengthWrong, fingerprintText } from '../../../lib/remote_actions/keyText.js';
  import { untrack, tick } from 'svelte';
  import { rememberOtaDraft, otaDraft, discardOtaDraft, rememberOtaForm, otaForm, frequencyHz } from '../../../lib/remote_actions/radioOtaDrafts.js';
  import { Button, Input, Modal, Icon } from '@chrissnell/chonky-ui';
  import RadioOtaCampaign from './RadioOtaCampaign.svelte';
  import { otaRequest, otaProgress, otaPhase, otaStartPath, otaPreflightPath, otaCampaignPath, createOtaDelta, deltaManifestBytes, deltaText, deltaBlocker, deltaSendBlocker, otaImageDetails, generateRouteSecret, otaBoards, otaBoard, otaSpreadingFactors, formatRelayNames, relayName, parseRelayChain, otaSigningKeyExport, manifestVersionMax, manifestText } from '../../../lib/remote_actions/radioOta.js';
  let { open = $bindable(false), target, credential } = $props();
  // A prop getter can depend on the whole parent conversation object. Buffer
  // primitive identity/open values so replacing that object for an incoming
  // APRS message cannot retrigger the initialization effect for the same call.
  const station = $derived(target);
  const showing = $derived(open);
  let imageInput=$state(null);

  let cfg = $state(null), job = $state(null), firmware = $state(null);
  let err = $state(''), busy = $state(false), ready = $state(false), engineError = $state('');
  let pendingAction = $state('');
  let campaignChanges = $state(0);
  let delta = $state(null), deltaBase = $state(null);
  // Bound, not derived: a one-way open attribute closes the panel at each status poll.
  let deltaOpen = $state(false);
  let showRouteKey = $state(false), routeKeyNotice = $state('');
  let controller = $state(''), signedTarget = $state(''), imageDetails = $state(null);
  let options = $state({expected_version:'', serve_from:'', depot_slot:0, delta_slot:1, image_board:'', replace_existing:false, require_offline:false, exercise_confirm_timeout:false, unsigned:false, allow_older:false});
  // Operator signing key (public part); the seed stays in Graywolf and its export.
  let signing = $state(null), signingId = $state('1'), signingNotice = $state(''), keyImport = $state(null);
  const signs = $derived(!!signing?.present && !options.unsigned);
  const deltaConflict = $derived(delta ? deltaSendBlocker(options, !!signing?.present) : '');
  const deltaMissing = $derived(deltaBlocker({firmware, imageDetails, version:options.expected_version, versionTooLong, signingKey:!!signing?.present, unsigned:options.unsigned}));
  const versionTooLong = $derived(signs && options.expected_version.trim().length > manifestVersionMax);
  let frequencies = $state({normal:'',transfer:'',target_normal:''});
  let generation = 0;
  let sessionController;
  let refreshing = false, refreshSequence = 0, appliedRefresh = 0;
  let stablePorts=$state([]);
  const bridgePorts=$derived([...stablePorts,...ports.filter(p=>!/^\/dev\/tty(?:ACM|USB)/.test(p.path))]);
  let editing = $state(false), ports = $state([]), loaded = $state(false);
  const running = $derived(job?.state === 'running');
  const separateService=$derived(!!cfg?.target_normal && ['frequency_hz','bandwidth_hz','spreading_factor','coding_rate','power_dbm'].some(k=>cfg.target_normal[k]!==cfg.normal[k]));
  const base = $derived(`/radio-ota/${encodeURIComponent(target)}`);
  const emptyProfile = () => ({ frequency_hz: 0, bandwidth_hz: 125000, spreading_factor: 7, coding_rate: 6, power_dbm: 2 });

  function isCurrent(destination, requestGeneration) {
    return destination === target && open && requestGeneration === generation;
  }
  async function refresh(destination, first = false, requestGeneration = generation) {
    if (refreshing && !first) return;
    refreshing = true;
    const sequence = ++refreshSequence;
    try {
      const data = await otaRequest(`/radio-ota/${encodeURIComponent(destination)}`, {signal:sessionController?.signal});
      if (!isCurrent(destination, requestGeneration)) return;
      controller = data.controller || ''; signedTarget = data.signed_target || credential?.signed_target || target;
      stablePorts=data.stable_ports || [];
      if (sequence >= appliedRefresh) { job = data.job; appliedRefresh = sequence; }
      ready = data.engine_ready; engineError = data.engine_error;
      if (first) {
        showRouteKey = false; routeKeyNotice = '';
        cfg = { ...data.settings, target_board: data.settings.target_board || '', relay_recipient:data.settings.relay_recipient || '', relay_name: relayName(data.settings), chain_text: formatRelayNames(data.settings.chain), route_secret: '', normal: data.settings.normal.frequency_hz ? data.settings.normal : emptyProfile(),
          transfer: data.settings.transfer.frequency_hz ? data.settings.transfer : emptyProfile() };
        frequencies = {normal: cfg.normal.frequency_hz ? String(cfg.normal.frequency_hz / 1000000) : '', transfer: cfg.transfer.frequency_hz ? String(cfg.transfer.frequency_hz / 1000000) : '',target_normal:cfg.target_normal?.frequency_hz ? String(cfg.target_normal.frequency_hz / 1000000):''};
        editing = !cfg.bridge; loaded = true;
      }
      // A radio settings draft skips the first read, so do not depend on it.
      if (first || !signing) loadSigningKey();
    } catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) refreshing = false; }
  }
  $effect(() => {
    const destination = station;
    if (!showing || !destination) return;
    // Only opening or changing station starts a new read. Editing fields must
    // not make this effect reload the saved settings.
    const requestGeneration = ++generation;
    const requests = new AbortController();
    sessionController = requests;
    refreshing = false; refreshSequence = 0; appliedRefresh = 0;
    untrack(() => {
      showRouteKey = false; routeKeyNotice = '';
      loaded = false; cfg = null; job = null; firmware = null; delta = null; deltaBase = null; deltaOpen = false; imageDetails = null; err = '';
      busy = false; pendingAction = ''; ready = false; engineError = '';
      options = {expected_version:'', serve_from:'', depot_slot:0, delta_slot:1, image_board:'', replace_existing:false, require_offline:false, exercise_confirm_timeout:false, unsigned:false, allow_older:false};
      signingNotice = '';
      const form = otaForm(destination);
      if (form) {
        ({ firmware, imageDetails, delta, options } = form);
        if (firmware && !imageDetails) readImageDetails(firmware);
      }
      const draft = otaDraft(destination);
      if (draft) { cfg = { ...draft.settings, relay_recipient: draft.settings.relay_recipient || '', relay_name: draft.settings.relay_name ?? relayName(draft.settings) }; frequencies = draft.frequencies; editing = true; loaded = true; }
      refresh(destination, !draft, requestGeneration);
    });
    otaRequest('/kiss/available-serial-ports', {signal:requests.signal}).then(p => { if (isCurrent(destination, requestGeneration)) ports = p; }).catch(() => {});
    const timer = setInterval(() => refresh(destination, !loaded, requestGeneration), 1500);
    return () => {
      clearInterval(timer);
      requests.abort();
      untrack(() => {
        rememberOtaForm(destination, { firmware, imageDetails: $state.snapshot(imageDetails), delta: $state.snapshot(delta), options: $state.snapshot(options) });
        if (cfg && editing) rememberOtaDraft(destination, $state.snapshot(cfg), $state.snapshot(frequencies));
      });
      ++generation;
    };
  });
  // The file field is rebuilt with the window: show the kept selection in it.
  $effect(() => { if (firmware) restoreFirmwareInput(imageInput); });
  function generateRouteKey() {
    if (busy || running || !cfg?.relay_name) return;
    if ((cfg.has_route_secret || cfg.route_secret) && !window.confirm('Generate a different route key for initial provisioning? For a firmware update of an existing route, keep its existing key. Saving a new key here does not send it to any device. The relay and target must be provisioned with that same key before this route can be used.')) return;
    err = ''; routeKeyNotice = '';
    try {
      cfg.route_secret = generateRouteSecret();
      showRouteKey = false;
      routeKeyNotice = 'Initial provisioning key generated. Before deploying this route, provision the relay and target with this same key and save it in Graywolf. No device has been changed.';
    } catch (e) { err = e.message; }
  }
  async function revealRouteKey() {
    if (busy || running) return;
    if (!window.confirm('Show the saved route key in clear so it can be copied to another board? Anyone who sees it can build route frames for this network.')) return;
    const destination = target, requestGeneration = generation;
    err = ''; routeKeyNotice = '';
    try {
      const result = await otaRequest(`${base}/route-key/reveal`, {method: 'POST', signal:sessionController?.signal});
      if (!isCurrent(destination, requestGeneration)) return;
      cfg.route_secret = result.route_secret; showRouteKey = true;
      routeKeyNotice = 'Saved route key shown. Copy it into the new board\'s Remote Management page and check that both show the same fingerprint.';
    } catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
  }
  async function copyRouteKey() {
    if (busy || running || !cfg?.route_secret) return;
    try {
      if (!navigator.clipboard?.writeText) throw new Error('Clipboard unavailable');
      await navigator.clipboard.writeText(cfg.route_secret);
      routeKeyNotice = 'Route key copied.';
    } catch {
      showRouteKey = true;
      await tick();
      document.getElementById('ota-route-key')?.select();
      routeKeyNotice = 'Press Ctrl+C to copy the selected route key.';
    }
  }
  async function cancelSettings() {
    const destination = target, requestGeneration = generation;
    discardOtaDraft(target);
    await refresh(target, true);
    if (isCurrent(destination, requestGeneration)) editing = false;
  }
  async function save() {
    const destination = target, requestGeneration = generation;
    busy = true; err = '';
    pendingAction = 'Saving OTA settings…';
    try {
      const body = { ...cfg, normal: {...cfg.normal, frequency_hz: frequencyHz(frequencies.normal)},
        transfer: {...cfg.transfer, frequency_hz: frequencyHz(frequencies.transfer)} };
      body.target_normal=cfg.target_normal?{...cfg.target_normal,frequency_hz:frequencyHz(frequencies.target_normal)}:null;
      body.via = (cfg.relay_name || '').trim().toUpperCase(); body.relay_recipient = '';
      body.chain = body.via ? parseRelayChain(cfg.chain_text) : []; delete body.chain_text; delete body.relay_name;
      const saved = await otaRequest(`${base}/settings`, {method: 'PUT', body, signal:sessionController?.signal});
      if (!isCurrent(destination, requestGeneration)) return;
      cfg = { ...saved, relay_recipient: saved.relay_recipient || '', relay_name: relayName(saved), chain_text: formatRelayNames(saved.chain), route_secret: '' };
      discardOtaDraft(target); editing = false; showRouteKey = false; routeKeyNotice = '';
    }
    catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) { busy = false; pendingAction = ''; } }
  }
  function restoreFirmwareInput(input) {
    if (!firmware || !input || input.files?.length) return;
    try { const transfer=new DataTransfer(); transfer.items.add(firmware); input.files=transfer.files; }
    catch { /* The selected File stays authoritative even without DataTransfer. */ }
  }
  function removeFirmware() {
    firmware=null;imageDetails=null;delta=null;err='';
    if(imageInput)imageInput.value='';
  }
  async function selectFirmware(event) {
    const file = event.currentTarget.files?.[0] || null;
    if (!file) { restoreFirmwareInput(event.currentTarget); return; }
    firmware = file; imageDetails = null; delta = null; err = '';
    await readImageDetails(file);
  }
  async function readImageDetails(file) {
    try {
      const details = await otaImageDetails(file);
      if (firmware === file) imageDetails = details;
    } catch (e) { if (firmware === file) err = e.message; }
  }
  async function checkPreparation() {
    if (busy || deltaConflict || !otaBoard(cfg?.target_board) || !firmware || !imageDetails || !options.expected_version.trim() || running || !ready) return;
    if (!window.confirm(`Check the route to ${target} using controller USB ${cfg.bridge}? Controller / relay service: ${cfg.normal.frequency_hz / 1000000} MHz. Target service: ${(cfg.target_normal || cfg.normal).frequency_hz / 1000000} MHz. Graywolf will configure the selected route roles with signed commands if necessary. These roles are retained for later updates. The image is uploaded to Graywolf for local checks only; no firmware blocks or activation will be sent. ${separateService ? 'Coordination firmware v1 is required. The relay temporarily joins the target; authenticated closure then restores its own service.' : 'After the HMAC check, allow at least 65 seconds for session release and another normal-state check.'} The relay is unavailable for APRS traffic during preparation as well as during the update. Existing image checkpoints are preserved.`)) return;
    busy = true; err = '';
    pendingAction = 'Sending preparation request to Graywolf…';
    const destination = target, requestGeneration = generation;
    try {
      const manifest = delta ? deltaManifestBytes(delta.manifest) : null;
      const result = await otaRequest(otaPreflightPath(base, options, manifest), {method:'POST',body:firmware,binary:true,signal:sessionController?.signal});
      if (isCurrent(destination, requestGeneration)) { job = result; appliedRefresh = ++refreshSequence; }
    }
    catch(e){if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err=e.message;}
    finally{if (isCurrent(destination, requestGeneration)) { busy=false; pendingAction=''; }}
  }
  async function createDelta() {
    if (busy || running || deltaMissing) return;
    busy = true; err = '';
    pendingAction = 'Creating the patch in Graywolf…';
    const destination = target, requestGeneration = generation, file = firmware;
    try {
      const result = await createOtaDelta(base, options, file, deltaBase, sessionController?.signal);
      if (isCurrent(destination, requestGeneration) && firmware === file) { delta = result; deltaBase = null; }
    }
    catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) { busy = false; pendingAction = ''; } }
  }
  async function loadSigningKey() {
    try { signing = await otaRequest('/radio-ota-signing-key', {signal:sessionController?.signal}); }
    catch (e) { if (e.name !== 'AbortError') signingNotice = e.message; }
  }
  async function createSigningKey() {
    const id = Number(signingId);
    if (!Number.isInteger(id) || id < 1 || id > 255) { signingNotice = 'Key id must be 1–255.'; return; }
    if (!window.confirm(`Create signing key ${id}? Export its backup at once: without it, a lost key means visiting every station that trusts it.`)) return;
    try { signing = await otaRequest('/radio-ota-signing-key', {method:'POST', body:{key_id:id}}); signingNotice = 'Key created. Export the backup now and keep it offline.'; }
    catch (e) { signingNotice = e.message; }
  }
  async function exportSigningKey() {
    try {
      const blob = await otaSigningKeyExport();
      const url = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = url; link.download = 'graywolf-ota-signing-key.json';
      document.body.appendChild(link); link.click(); link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      signingNotice = 'Backup downloaded. It contains the secret key: keep it offline, never on a station.';
    } catch (e) { signingNotice = e.message; }
  }
  async function importSigningKey() {
    const file = keyImport?.files?.[0];
    if (!file) return;
    try {
      signing = await otaRequest('/radio-ota-signing-key/import', {method:'POST', body:file, binary:true});
      signingNotice = 'Signing key restored.';
    } catch (e) { signingNotice = e.message; }
    finally { keyImport.value = ''; }
  }
  async function removeSigningKey() {
    if (!window.confirm(`Remove signing key ${signing?.key_id} from Graywolf? Without its backup, the stations that trust it can only be updated after a local key change.`)) return;
    try { signing = await otaRequest('/radio-ota-signing-key', {method:'DELETE'}); signingNotice = 'Signing key removed from Graywolf.'; }
    catch (e) { signingNotice = e.message; }
  }
  async function copyPublicKey() {
    try { await navigator.clipboard.writeText(signing.public_key); signingNotice = 'Public key copied. Paste it on the station with key id ' + signing.key_id + '.'; }
    catch { signingNotice = 'Copy failed: select the public key and copy it.'; }
  }
  async function start() {
    if (busy || !otaBoard(cfg?.target_board) || !firmware || !imageDetails || !options.expected_version.trim() || running || !ready || versionTooLong || deltaConflict || (delta && !delta.fits)) return;
    const mode = options.exercise_confirm_timeout ? 'VALIDATION: withhold confirmation for 190 seconds, observe automatic rollback, reactivate and confirm.' : 'Activate and immediately confirm the new firmware.';
    const replacement = options.replace_existing ? `Discard the inactive candidate and its resume point first.${delta ? ' Also discard what the patch storage holds.' : ''}` : 'Keep the existing resume point.';
    if (!window.confirm(`Update ${target}, signed identity ${signedTarget}, controller ${controller}, target board ${otaBoard(cfg.target_board).label}, with ${firmware.name} (${options.expected_version.trim()})?\n${imageDetails.sha256 || 'SHA-256 will be calculated by Graywolf after upload.'}\n128-byte blocks; ${delta ? `signed patch of ${delta.patch_size} bytes, for a station running ${delta.base_sha256.slice(0, 8)}…${delta.needs_p2 ? '' : `, kept in depot slot ${options.delta_slot}`}` : 'compressed pages when the station can read them'}.\nController USB: ${cfg.bridge}. Controller / relay service: ${cfg.normal.frequency_hz / 1000000} MHz; target service: ${(cfg.target_normal || cfg.normal).frequency_hz / 1000000} MHz; transfer: ${cfg.transfer.frequency_hz / 1000000} MHz. Relay: ${cfg.via || 'direct'}; RF recipient: ${cfg.relay_recipient || cfg.via || 'none'}.\nGraywolf prepares and rechecks this route before sending firmware. Route roles are retained for subsequent updates. The relay is unavailable for APRS traffic during the operation.\n${options.depot_slot ? `Kept in depot slot ${options.depot_slot}, not installed.` : 'Installed and activated.'}\n${options.serve_from.trim() ? `Image sent by ${options.serve_from.trim().toUpperCase()}, which must already run it.` : 'Image sent by this controller.'}\n${mode}\n${replacement}\n${options.allow_older ? 'An older version than the one running is accepted.\n' : ''}${options.require_offline ? 'Require target Wi-Fi off and no active IP interface.' : 'Target offline check not requested.'}\n${signs ? `Signed manifest with key ${signing.key_id} (fingerprint ${signing.fingerprint}).` : 'No signed manifest: refused by a station that requires signatures.'}`)) return;
    busy = true; err = '';
    pendingAction = 'Sending update request to Graywolf…';
    const destination = target, requestGeneration = generation;
    try {
      const result = await otaRequest(otaStartPath(base, options, delta), { method: 'POST', body: firmware, binary: true, signal:sessionController?.signal });
      if (isCurrent(destination, requestGeneration)) { job = result; appliedRefresh = ++refreshSequence; }
    }
    catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) { busy = false; pendingAction = ''; } }
  }
  async function addToCampaign() {
    if (busy || !firmware || !imageDetails || !options.expected_version.trim() || versionTooLong || deltaConflict || (delta && !delta.fits)) return;
    const destination = target, requestGeneration = generation;
    busy = true; err = '';
    pendingAction = 'Adding this update to the campaign…';
    try {
      await otaRequest(otaCampaignPath(base, options, delta), {method:'POST', body:firmware, binary:true, signal:sessionController?.signal});
      if (isCurrent(destination, requestGeneration)) campaignChanges++;
    }
    catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) { busy = false; pendingAction = ''; } }
  }
  async function restartServer() {
    if (busy || !window.confirm(`Restart ${job.serve_from}, the station serving this transfer? ${target} keeps its progress; resume afterwards.`)) return;
    const destination = target, requestGeneration = generation;
    busy = true; err = '';
    pendingAction = 'Requesting serving station restart…';
    try {
      const result = await otaRequest(`${base}/restart-server`, {method: 'POST', signal:sessionController?.signal});
      if (isCurrent(destination, requestGeneration)) { job = result; appliedRefresh = ++refreshSequence; }
    }
    catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) { busy = false; pendingAction = ''; } }
  }
  async function pause() {
    if (busy) return;
    const destination = target, requestGeneration = generation;
    busy = true; err = '';
    pendingAction = 'Requesting pause…';
    try {
      const result = await otaRequest(`${base}/pause`, {method: 'POST', signal:sessionController?.signal});
      if (isCurrent(destination, requestGeneration)) { job = result; appliedRefresh = ++refreshSequence; }
    }
    catch (e) { if (isCurrent(destination, requestGeneration) && e.name !== 'AbortError') err = e.message; }
    finally { if (isCurrent(destination, requestGeneration)) { busy = false; pendingAction = ''; } }
  }
</script>

<Modal class="radio-ota-modal" bind:open onInteractOutside={(event) => event.preventDefault()}>
  <Modal.Header>
    <h3>Firmware update over LoRa · {target}</h3>
    <Modal.Close aria-label="Close firmware update"><Icon name="x" size="lg" /></Modal.Close>
  </Modal.Header>
  <Modal.Body>
    <div class="ota">
      <p>Controller: {controller || 'loading…'} · RF recipient: {target} · Signed station: {signedTarget || 'loading…'}. The installed control key is used.</p>
      {#if loaded && !ready}<p role="alert" class="error">{engineError}</p>{/if}
      {#if cfg}
        <div class="settings-heading">
          <span>Radio bridge: {cfg.bridge || 'not configured'} · {cfg.via ? `via ${[relayName(cfg), ...parseRelayChain(cfg.chain_text).map(h => h.recipient || h.callsign)].join(' → ')}` : 'direct'}</span>

        </div>
        {#if editing}
          <Button variant="secondary" size="sm" disabled={running || busy} onclick={cancelSettings}>Cancel settings changes</Button>
          <fieldset disabled={running || busy}>
            <legend>Save once for this station</legend>
            <label for="ota-target-board">Target board (required)</label>
            <select id="ota-target-board" bind:value={cfg.target_board} required>
              <option value="" disabled>Select the target board</option>
              {#each otaBoards as board}<option value={board.value}>{board.label}</option>{/each}
            </select>
            {#if otaBoard(cfg.target_board)}<p>{otaBoard(cfg.target_board).validation}</p>{/if}
            <details class="help"><summary>?</summary><p>The board of the station being updated, not of the USB controller. Graywolf cannot tell a Heltec image from a QRP Labs image by its chip: select the exact board.</p></details>
            <label for="ota-bridge">Controller USB port on the Graywolf host</label>
            <input id="ota-bridge" list="ota-ports" bind:value={cfg.bridge} placeholder="COM4 or /dev/serial/by-id/…" />
            <datalist id="ota-ports">{#each bridgePorts as port}<option value={port.path}>{port.description || port.path}</option>{/each}</datalist>
            <label for="ota-via">Relay, as named on the air (empty for direct)</label>
            <Input id="ota-via" bind:value={cfg.relay_name} maxlength={9} placeholder="FLGSTF or N0CALL-10" />
            {#if cfg.relay_name}
              {#if cfg.via && cfg.relay_recipient && cfg.relay_recipient === cfg.relay_name.trim().toUpperCase()}<p>Signed identity, from its control key: {cfg.via}</p>{/if}
              <label for="ota-relay-chain">Further relays towards the target (optional)</label>
              <Input id="ota-relay-chain" bind:value={cfg.chain_text} placeholder="RELAY2, RELAY3" />
              <details class="help"><summary>?</summary><p>Nearest first, each as named on the air. Each relay needs the route key, digipeating enabled and a control key in Graywolf; a chain uses one common service profile.</p></details>
              <label for="ota-route-key">Shared route key {cfg.has_route_secret ? '(saved; leave blank to keep)' : ''}</label>
              <input id="ota-route-key" type={showRouteKey ? 'text' : 'password'} bind:value={cfg.route_secret} autocomplete="new-password" spellcheck="false" />
              {#if keyLengthText(cfg.route_secret)}<p class:bad-key={keyLengthWrong(cfg.route_secret)}>{keyLengthText(cfg.route_secret)}</p>{/if}
              {#if cfg.route_key_fingerprint && !cfg.route_secret}<p>{fingerprintText(cfg.route_key_fingerprint)}</p>{/if}
              {#if !cfg.has_route_secret && cfg.network_key_fingerprint && !cfg.route_secret}<p>Network route key (fingerprint {cfg.network_key_fingerprint}) will be used unless you enter another key.</p>{/if}
              <div class="buttons">
                <Button variant="secondary" size="sm" disabled={running || busy} onclick={generateRouteKey}>Generate route key (initial setup)</Button>
                <Button variant="secondary" size="sm" disabled={running || busy || !cfg.route_secret} onclick={() => showRouteKey = !showRouteKey}>{showRouteKey ? 'Hide route key' : 'Show route key'}</Button>
                <Button variant="secondary" size="sm" disabled={running || busy || !cfg.route_secret} onclick={copyRouteKey}>Copy route key</Button>
                <Button variant="secondary" size="sm" disabled={running || busy || !!cfg.route_secret || !(cfg.has_route_secret || cfg.network_key_fingerprint)} onclick={revealRouteKey}>Reveal saved route key</Button>
              </div>
              {#if routeKeyNotice}<p role="status">{routeKeyNotice}</p>{/if}
              <details class="help"><summary>?</summary><p>The same key must be installed on every relay and target. Keep the saved key for updates; generate one only when setting up a new network, then install it on each board. Nothing is sent over radio from here.</p></details>
            {:else if cfg.has_route_secret || cfg.network_key_fingerprint}
              <p>Route key saved in Graywolf (fingerprint {cfg.route_key_fingerprint || cfg.network_key_fingerprint}). Not used by direct transfers; reveal it to provision a new board.</p>
              {#if cfg.route_secret}<input id="ota-route-key" type="text" readonly value={cfg.route_secret} spellcheck="false" />{/if}
              <div class="buttons">
                <Button variant="secondary" size="sm" disabled={running || busy || !!cfg.route_secret} onclick={revealRouteKey}>Reveal saved route key</Button>
                <Button variant="secondary" size="sm" disabled={running || busy || !cfg.route_secret} onclick={copyRouteKey}>Copy route key</Button>
              </div>
              {#if routeKeyNotice}<p role="status">{routeKeyNotice}</p>{/if}
            {/if}
            <label><input type="checkbox" bind:checked={cfg.campaigns} disabled={running || busy} />Allow this station in update campaigns</label>
            <label><input type="checkbox" checked={!!cfg.target_normal} onchange={e=>{cfg.target_normal=e.currentTarget.checked?emptyProfile():null;frequencies.target_normal='';}} disabled={running || busy} />Target uses a different service profile</label>
            <div class="profiles">
              {#each [['normal', 'Controller / relay service profile'], ...(cfg.target_normal ? [['target_normal','Target service profile']]:[]), ['transfer', 'Temporary transfer profile']] as [name, title]}
                <fieldset><legend>{title}</legend>
                  <label for={`ota-${name}-frequency`}>Frequency (MHz)</label>
                  <input id={`ota-${name}-frequency`} type="text" inputmode="decimal" bind:value={frequencies[name]} placeholder="433.775" required />
                  <label for={`ota-${name}-bandwidth`}>Bandwidth (kHz)</label>
                  <select id={`ota-${name}-bandwidth`} bind:value={cfg[name].bandwidth_hz}>
                    {#each [7800,10400,15600,20800,31250,41700,62500,125000,250000,500000] as hz}<option value={hz}>{hz / 1000}</option>{/each}
                  </select>
                  <label for={`ota-${name}-sf`}>Spreading factor</label>
                  <select id={`ota-${name}-sf`} bind:value={cfg[name].spreading_factor}>
                    {#if !otaSpreadingFactors(cfg.target_board,name,!!cfg.target_normal).includes(cfg[name].spreading_factor)}
                      <option value={cfg[name].spreading_factor} disabled>SF{cfg[name].spreading_factor} (unsupported by target)</option>
                    {/if}
                    {#each otaSpreadingFactors(cfg.target_board,name,!!cfg.target_normal) as sf}<option value={sf}>SF{sf}</option>{/each}
                  </select>
                  <label for={`ota-${name}-cr`}>Coding rate</label>
                  <select id={`ota-${name}-cr`} bind:value={cfg[name].coding_rate}>
                    {#each [5,6,7,8] as cr}<option value={cr}>4/{cr}</option>{/each}
                  </select>
                  <label for={`ota-${name}-power`}>Power (dBm)</label>
                  <input id={`ota-${name}-power`} type="number" min="2" max="20" bind:value={cfg[name].power_dbm} required />
                </fieldset>
              {/each}
            </div>
            {#if cfg.target_normal}<p>A different target service profile needs a relay: it joins the target temporarily and returns to its own service afterwards.</p>{/if}
            <Button onclick={save} disabled={busy || !otaBoard(cfg.target_board)}>Save OTA settings</Button>
          </fieldset>
        {/if}
        {#if !editing}
          <table class="saved-profiles" aria-label="Saved radio settings">
            <thead><tr><th scope="col">Profile</th><th scope="col">Frequency</th><th scope="col">LoRa</th></tr></thead>
            <tbody>
              {#each [['normal', 'Controller / relay service'], ...(cfg.target_normal ? [['target_normal','Target service']]:[]), ['transfer', 'Transfer']] as [name, title]}
                <tr><th scope="row">{title}</th><td>{cfg[name].frequency_hz / 1000000} MHz</td>
                  <td>BW{cfg[name].bandwidth_hz / 1000} · SF{cfg[name].spreading_factor} · 4/{cfg[name].coding_rate} · {cfg[name].power_dbm} dBm</td></tr>
              {/each}
            </tbody>
          </table>
          <Button variant="secondary" disabled={running || busy} onclick={() => editing = true}>View / edit radio settings</Button>
        {/if}
          {#if !cfg.target_board}<p role="status">Select the target board in radio settings before checking or updating.</p>{/if}
          {#if editing}<p role="status">Save OTA settings before checking or updating. You can select the firmware below while editing.</p>{/if}
          <label for="ota-image">Application firmware (.bin)</label>
          <input id="ota-image" type="file" accept=".bin" bind:this={imageInput} disabled={running || busy} onchange={selectFirmware} oncancel={(event)=>restoreFirmwareInput(event.currentTarget)} />
          {#if firmware}
            <label for="ota-selected-filename">Selected firmware filename (select text to copy)</label>
            <input id="ota-selected-filename" type="text" readonly value={firmware.name} spellcheck="false" />
            <Button variant="secondary" size="sm" disabled={running || busy} onclick={removeFirmware}>Remove selected firmware</Button>
          {/if}
          <p>Application image (*-app.bin) for {options.depot_slot && options.image_board ? otaBoard(options.image_board)?.label : otaBoard(cfg.target_board)?.label || 'the selected board'}, not a merged *-full.bin.</p>
          {#if imageDetails}<p>Image descriptor: {imageDetails.descriptor} · {imageDetails.size} bytes · 128-byte blocks · uncompressed</p><p class="hash">SHA-256: {imageDetails.sha256 || 'calculated by Graywolf after upload (browser has no WebCrypto)'}</p>{/if}
          <details class="signing">
            <summary>Operator signing key {signing?.present ? `· key ${signing.key_id} · fingerprint ${signing.fingerprint}` : '· none'}</summary>
            {#if signing?.present}
              <p>Images are signed with key {signing.key_id}, created {signing.created}. Install this public key and key id on each station (WebUI or USB console), and compare the fingerprint {signing.fingerprint}.</p>
              <input type="text" readonly value={signing.public_key} aria-label="Signing public key" />
              <div class="row">
                <Button variant="secondary" onclick={copyPublicKey}>Copy public key</Button>
                <Button variant="secondary" onclick={exportSigningKey}>Export backup</Button>
                <Button variant="secondary" onclick={removeSigningKey}>Remove from Graywolf</Button>
              </div>
            {:else}
              <p>No signing key: images are sent without a signed manifest. Create a key, export its backup at once, then install the public key on the stations.</p>
              <label for="ota-signing-id">Key id</label>
              <input id="ota-signing-id" type="number" min="1" max="255" bind:value={signingId} />
              <div class="row">
                <Button variant="secondary" onclick={createSigningKey}>Create signing key</Button>
              </div>
              <label for="ota-signing-import">Restore a backup</label>
              <input id="ota-signing-import" type="file" accept="application/json,.json" bind:this={keyImport} onchange={importSigningKey} />
            {/if}
            {#if signingNotice}<p role="status">{signingNotice}</p>{/if}
          </details>
          <fieldset disabled={running || busy}>
            <legend>This update only</legend>
            <label for="ota-expected-version">Expected firmware version</label>
            <input id="ota-expected-version" type="text" maxlength="40" bind:value={options.expected_version} oninput={() => delta=null} placeholder="Version reported by the candidate, e.g. 4.0.2RXT-OTA2.2" required />
            <p>As reported by the new firmware after reboot (file name without .bin).</p>
            {#if versionTooLong}<p role="alert">A signed manifest holds at most {manifestVersionMax} characters: shorten the version or send unsigned.</p>{/if}
            {#if signing?.present}
              <label><input type="checkbox" bind:checked={options.unsigned} /> Send unsigned (image built before signed manifests)</label>
              <details class="help"><summary>?</summary><p>Graywolf signs every image with key {signing.key_id} unless this is ticked. A station that requires signatures refuses an unsigned image; older firmware ignores the signature.</p></details>
            {/if}
            <details class="help" bind:open={deltaOpen}>
              <summary>Delta update: send a patch (optional)</summary>
              <p>Graywolf compares the firmware selected above with the one {target} runs, then creates and signs the patch. Nothing is transmitted at this step. Install patch then sends it; the station rebuilds the firmware, checks its signed SHA-256 and activates it like a complete image. The station needs firmware able to apply patches.</p>
              {#if delta}
                <p>{deltaText(delta)}</p>
                <p class="hash">Base SHA-256: {delta.base_sha256}</p>
                {#if !delta.needs_p2}
                  <label for="ota-delta-slot">Patch storage on {target}</label>
                  <select id="ota-delta-slot" bind:value={options.delta_slot}>
                    <option value={1}>Image depot, slot 1</option>
                    <option value={2}>Image depot, slot 2</option>
                  </select>
                  <p>If this slot holds an image, tick Discard the previous inactive candidate below: the patch replaces it.</p>
                {/if}
                <Button variant="secondary" size="sm" disabled={busy || running} onclick={() => delta=null}>Discard this patch</Button>
              {:else}
                <label for="ota-delta-base">Current firmware of {target}: leave empty if Graywolf sent it</label>
                <input id="ota-delta-base" type="file" disabled={busy || running} onchange={(e) => deltaBase=e.currentTarget.files?.[0] ?? null} />
                <Button variant="secondary" size="sm" disabled={busy || running || !!deltaMissing} onclick={createDelta}>Create patch</Button>
                {#if deltaMissing}<p role="status">{deltaMissing}</p>{/if}
              {/if}
              {#if deltaConflict}<p role="alert">{deltaConflict}</p>{/if}
            </details>
            <label for="ota-serve-from">Served by (optional, as named on the air)</label>
            <Input id="ota-serve-from" bind:value={options.serve_from} maxlength={9} placeholder="FLGSTF" />
            <details class="help"><summary>?</summary><p>A station that runs this exact image, or keeps it in its image depot, and hears the target directly sends it instead of Graywolf. Graywolf still authorises, follows and activates. The station needs a control key in Graywolf. If your controller does not hear the target, set the same station as the relay next to it in the OTA settings: it then relays your signed orders and sends the image from its own flash. Behind other relays, every relay and the USB controller need firmware OTA2.14 or later; a pause then takes a few minutes.</p></details>
            <label for="ota-depot-slot">Destination</label>
            <select id="ota-depot-slot" bind:value={options.depot_slot}>
              <option value={0}>Install and activate on {target}</option>
              <option value={1}>Keep in {target}'s image depot, slot 1 (not installed)</option>
              <option value={2}>Keep in {target}'s image depot, slot 2 (not installed)</option>
            </select>
            {#if options.depot_slot}
              <label for="ota-image-board">Image built for</label>
              <select id="ota-image-board" bind:value={options.image_board}>
                <option value="">Same board as {target}</option>
                {#each otaBoards as board}<option value={board.value}>{board.label}</option>{/each}
              </select>
              <details class="help"><summary>?</summary><p>Image depot of boards with at least 8 MB (Heltec V3, QRP Labs, T-Beam 1W): the image is checked but never installed, and the station can then serve it to neighbours of that board.</p></details>
            {/if}
            <label><input type="checkbox" bind:checked={options.replace_existing} /> Discard the previous inactive candidate (erases its resume point)</label>
            <label><input type="checkbox" bind:checked={options.allow_older} /> Install an older version than the one running</label>
            <label><input type="checkbox" bind:checked={options.require_offline} /> Require target offline (Wi-Fi off, no active IP interface)</label>
            <label><input type="checkbox" bind:checked={options.exercise_confirm_timeout} /> Validation: test automatic rollback before confirming</label>
            <details class="help"><summary>?</summary><p>Withholds confirmation for 190 seconds, checks the automatic rollback, then reactivates and confirms the new firmware.</p></details>
          </fieldset>
          {#if job}
            {#if !running}
              <h4>Previous attempt</h4>
              <p>Station: {job.target || target}{job.started ? ` · Started: ${new Date(job.started).toLocaleString()}` : ''}</p>
            {/if}
            {#if running && !job.options?.preflight_only}<progress max="100" value={otaProgress(job)} aria-label="Firmware update progress"></progress>{/if}
            <p aria-live="polite">{otaPhase(job)}{running && !job.options?.preflight_only ? ` · ${otaProgress(job)}%` : ''}</p>
            {#if running && job.serve_watching && job.phase === 'sending'}
              <p>Controller on normal profile · {job.serve_from} · {job.written} / {job.total} bytes · {job.serve_repairs || 0} retransmitted blocks</p>
              <p>{job.serve_report ? 'Last signed report #' + job.serve_report : 'Waiting for the first signed report'} · about once a minute, after a page is complete.</p>
            {:else if job.serve_report}
              <p>Last signed report #{job.serve_report} from {job.serve_from} · {job.serve_repairs || 0} retransmitted blocks</p>
            {/if}
            <p>Target board: {otaBoard(job.target_board)?.label || 'not recorded'}</p>
            <p>{manifestText(job)}</p>
            {#if job.compressed_size}<p>Sent as compressed pages: {job.compressed_size} bytes</p>{/if}
            {#if job.depot_unanswered}<p>Sent uncompressed: {job.serve_from} did not answer the request for its image depot. Every relay before it needs firmware OTA2.14 or later to pass this request on.</p>{/if}
            <p>Attempt: {job.options?.preflight_only ? 'route check only' : job.options?.exercise_confirm_timeout ? 'rollback validation' : 'normal'} · {job.block_size || 128}-byte blocks · expected {job.expected_version || 'not recorded'}</p>
            {#if job.roles_changed?.length}<p>Route roles saved on: {job.roles_changed.join(', ')}. These changes remain in the devices.</p>{/if}
            {#if job.relays_cleared?.length}<p>Relays of the previous route switched off: {job.relays_cleared.join(', ')}.</p>{/if}
            {#if job.relays_kept?.length}<p role="alert">Relays of the previous route not switched off: {job.relays_kept.join(', ')}. They may repeat the orders of this route and disturb it. Graywolf tries again at the next preparation.</p>{/if}
            {#if job.route_proof}<p>Authenticated initial firmware: {job.route_proof.version} · active 0x{job.route_proof.running.toString(16)} · boot 0x{job.route_proof.boot.toString(16)}</p>{/if}
            {#if job.depot}<p>Image depot: {job.depot.available ? job.depot.slots.map((d, i) => `slot ${i + 1}: ${d.complete ? `${d.board} · ${d.size} bytes${d.compressed_size ? ` (${d.compressed_size} compressed)` : ''} · SHA-256 ${d.sha256.slice(0, 8)}` : 'empty'}`).join(' · ') : 'none on this board'}</p>{/if}
            {#if job.final}<p>Installed: {job.final.version} · active 0x{job.final.running.toString(16)} · boot 0x{job.final.boot.toString(16)} · pending: {String(job.final.pending)}</p>{/if}
            {#if job.sha256}<p class="hash">Image SHA-256: {job.sha256}</p>{/if}
          {/if}
          {#if busy && pendingAction}<p role="status">{pendingAction}</p>{/if}
          <div class="buttons">
            <Button variant="secondary" onclick={checkPreparation} disabled={!!deltaConflict || editing || !cfg.bridge || !otaBoard(cfg.target_board) || !firmware || !imageDetails || !options.expected_version.trim() || !ready || busy || running}>Check preparation</Button>
            <Button onclick={start} disabled={!!deltaConflict || (delta && !delta.fits) || editing || !cfg.bridge || !otaBoard(cfg.target_board) || !firmware || !imageDetails || !options.expected_version.trim() || !ready || busy || running || versionTooLong}>{delta ? 'Install patch' : 'Update firmware'}</Button>
            {#if cfg.campaigns}<Button variant="secondary" onclick={addToCampaign} disabled={!!deltaConflict || (delta && !delta.fits) || editing || options.exercise_confirm_timeout || !cfg.bridge || !otaBoard(cfg.target_board) || !firmware || !imageDetails || !options.expected_version.trim() || busy || versionTooLong}>Add to campaign</Button>{/if}
            {#if running}<Button variant="secondary" onclick={pause} disabled={!job.can_pause || busy}>Pause</Button>{/if}
            {#if running && job.serve_from}<Button variant="secondary" onclick={restartServer} disabled={busy}>Restart serving station</Button>{/if}
          </div>
          <details class="help"><summary>?</summary><p>Check preparation verifies the route and sends no firmware. {cfg.via ? 'Relays are unavailable for APRS traffic during the operation, which is limited to two hours. ' : ''}Closing this window leaves the transfer running in Graywolf.</p></details>
          <RadioOtaCampaign refreshKey={campaignChanges} />
      {:else}<p>Loading station settings…</p>{/if}
    </div>
  </Modal.Body>
  <Modal.Footer>
    {#if err}<p role="alert" class="error action-error">{err}</p>{/if}
    <Button variant="secondary" onclick={() => open = false}>Close</Button>
  </Modal.Footer>
</Modal>

<style>
  .action-error { margin:0; flex:1; min-width:0; overflow-wrap:anywhere; max-height:30dvh; overflow-y:auto; }
  .bad-key { color: var(--color-danger, #d9534f); }
 :global(.radio-ota-modal) {width:min(760px,96vw);max-height:calc(100dvh - 24px)}
 :global(.radio-ota-modal > .modal-header) {gap:12px;padding:12px 16px}
 :global(.radio-ota-modal > .modal-header h3) {margin:0;font-size:14px}
 :global(.radio-ota-modal > .modal-body) {padding:16px;overflow-y:auto;min-height:0}
 :global(.radio-ota-modal > .modal-footer) {padding:10px 16px}

 .ota {display:flex;flex-direction:column;gap:10px;max-width:700px}
 .ota p {font-size:12px;margin:0;color:var(--color-text-muted)}
 .ota .error, .action-error {color:var(--color-danger,#cf4040)}
 fieldset {display:flex;flex-direction:column;gap:6px;border:1px solid var(--color-border);padding:12px;min-width:0}
 legend,label {font-size:12px} input,select {padding:7px;background:var(--color-surface);color:var(--color-text);border:1px solid var(--color-border);border-radius:4px;min-width:0}
 .profiles {display:grid;grid-template-columns:1fr 1fr;gap:8px;margin-top:8px}
 .settings-heading,.buttons {display:flex;align-items:center;gap:10px;flex-wrap:wrap;font-size:12px}
 .saved-profiles {width:100%;border-collapse:collapse;font-size:12px}.saved-profiles th,.saved-profiles td {text-align:left;padding:7px;border-bottom:1px solid var(--color-border)}
 progress {width:100%;height:20px}.hash {overflow-wrap:anywhere}
 details.help {font-size:12px;opacity:.85;margin:-2px 0 6px}
 details.help summary {cursor:pointer;width:fit-content;padding:0 6px;border:1px solid currentColor;border-radius:9px;list-style:none}
 details.help summary::-webkit-details-marker {display:none}
 @media(max-width:500px){.profiles{grid-template-columns:1fr}}
</style>
