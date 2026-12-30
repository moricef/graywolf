import { getBearerToken } from '../androidBridge.js';

// OTA never uses mock data: a network failure must not look like a completed update.
export async function otaRequest(path, { method = 'GET', body, binary = false, signal, timeoutMs = binary ? 60000 : 15000 } = {}) {
  const headers = {};
  const token = getBearerToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  if (body !== undefined) headers['Content-Type'] = binary ? 'application/octet-stream' : 'application/json';
  const controller = new AbortController();
  const cancel = () => controller.abort(signal.reason);
  if (signal?.aborted) cancel();
  else signal?.addEventListener('abort', cancel, {once:true});
  let timedOut = false;
  const timer = setTimeout(() => { timedOut = true; controller.abort(); }, timeoutMs);
  try {
    const res = await fetch(`/api${path}`, {
      method, credentials: 'same-origin', headers, signal:controller.signal,
      body: body === undefined ? undefined : binary ? body : JSON.stringify(body),
    });
    if (res.status === 401) window.location.hash = '#/login';
    let data;
    try {
      data = await res.json();
    } catch (e) {
      if (e.name !== 'SyntaxError') throw e;
      if (!res.ok) throw new Error(`HTTP ${res.status}`, {cause:e});
      throw new Error(`Invalid JSON response from Graywolf (HTTP ${res.status}).`, {cause:e});
    }
    if (!res.ok) throw new Error(data?.error || `HTTP ${res.status}`);
    return data;
  } catch (e) {
    if (timedOut) throw new Error(`Graywolf did not respond within ${timeoutMs / 1000} seconds. Reopen this window to read the current attempt before retrying; the request may already have been accepted.`);
    throw e;
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', cancel);
  }
}

export function otaProgress(job) {
  if (job?.state === 'succeeded') return 100;
  return job?.total > 0 ? Math.min(99, Math.floor(100 * job.written / job.total)) : 0;
}
export function otaPhase(job) {
  if (!job) return 'Ready';
  if (job.state === 'ready' && job.delta_base_sha256) return 'Running image matches the signed delta base. No firmware transferred.';
  if (job.state === 'ready') return 'Route checked; no firmware transferred';
  if (job.state === 'stale') return job.error || 'Settings changed; check preparation again';
  if (job.state === 'succeeded' && job.phase === 'stored') return `Image checked and kept in depot slot ${job.options?.depot_slot}; not installed`;
  if (job.state === 'succeeded') return job.post_install_verified ? 'Firmware updated, confirmed and installation verified' : 'Firmware confirmed over radio; final readback not recorded by this older job';
  if (job.state === 'interrupted') return job.error || 'Update interrupted by a Graywolf restart';
  if (job.state === 'failed') return job.error || 'Update failed';
  if (job.state === 'paused') return 'Paused. Allow up to one minute for radio recovery, then restart with the same firmware.';
  return ({ preparing_route:'Preparing signed radio route', checking_route:'Checking authenticated route', releasing_session:'Closing the preparation check. Saved firmware progress is preserved; this may include a 65-second wait for session expiry.', connecting: 'Contacting station', sending: 'Sending firmware', verifying: 'Verifying firmware',
    applying: 'Patch received; the station is rebuilding and checking the firmware', confirming: 'Starting and confirming new firmware', waiting_rollback: 'Validation: withholding confirmation for rollback',
    reactivating: 'Validation: rollback observed, reactivating candidate', checking_installation: 'Reading back installed version, partition and SHA-256', recovering: 'Recovering radio link',
    repairing: 'Repairing missing blocks', pausing: 'Pausing and restoring radio profile' })[job.phase] || 'Updating';
}

export function otaStartPath(base, options, delta = null) {
  const query = new URLSearchParams({expected_version: options.expected_version.trim()});
  for (const name of ['replace_existing', 'require_offline', 'exercise_confirm_timeout', 'unsigned', 'allow_older']) {
    if (options[name]) query.set(name, 'true');
  }
  const server = (options.serve_from || '').trim().toUpperCase();
  if (server) query.set('serve_from', server);
  if (options.depot_slot) {
    query.set('depot_slot', String(options.depot_slot));
    if (options.image_board) query.set('image_board', options.image_board);
  }
  if (delta) {
    query.set('delta_base', delta.base_sha256);
    query.set('delta_slot', String(delta.needs_p2 ? 1 : options.delta_slot || 1));
  }
  return `${base}/firmware${query.size ? `?${query}` : ''}`;
}

export const otaCampaignPath = (base, options, delta = null) => otaStartPath(base, options, delta).replace('/firmware?', '/campaign?');

export function campaignText(campaign) {
  const done = campaign.steps.filter(step => step.state === 'succeeded').length;
  const state = {draft:'not started', running:'running', paused:'paused', stopped:'stopped', done:'finished'}[campaign.state] || campaign.state;
  return `${state}, ${done} of ${campaign.steps.length} updated`;
}
export function campaignGroupText(group) {
  const stations = group.members.map(m => `${m.target} ${group.total ? Math.floor(100 * m.written / group.total) : 0} %${m.error ? ` (left: ${m.error})` : ''}`).join(', ');
  const state = {running:'Sending the image once to', done:'Image sent once to', failed:'Shared transfer not completed'}[group.state];
  return `${state}${group.state === 'failed' ? ':' : ''} ${stations}${group.error ? `. ${group.error}` : ''}`;
}
export function campaignStepText(step) {
  const server = step.served_by || step.options?.serve_from;
  const how = [step.options?.delta_base ? 'patch' : 'complete image', server ? `sent by ${server}` : '',
    step.options?.depot_slot ? `kept in depot slot ${step.options.depot_slot}` : ''].filter(Boolean).join(', ');
  const state = {pending:'waiting', running:'updating', succeeded:'done', failed:'failed'}[step.state] || step.state;
  return `${step.target}: ${step.expected_version} (${how}), ${state}${step.error ? `: ${step.error}` : ''}`;
}

export async function otaImageDetails(file, subtle = globalThis.crypto?.subtle) {
  if (file.size < 256 || file.size > 1966080) throw new Error('Select an ESP32 application image between 256 and 1966080 bytes');
  const bytes = await file.arrayBuffer();
  const descriptor = new TextDecoder().decode(new Uint8Array(bytes, 48, Math.min(32, Math.max(0, bytes.byteLength - 48)))).split('\0')[0];
  // WebCrypto is unavailable on plain HTTP LAN origins. Keep that operator
  // path usable; Graywolf always computes and verifies the authoritative hash.
  const digest = subtle ? await subtle.digest('SHA-256', bytes) : null;
  return {descriptor, size: bytes.byteLength, sha256: digest ? Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('') : ''};
}

// Available on plain HTTP LAN origins too; never fall back to Math.random.
export function generateRouteSecret(cryptoApi = globalThis.crypto) {
  if (typeof cryptoApi?.getRandomValues !== 'function') {
    throw new Error('Secure random generation is unavailable in this browser. Import an existing route key instead.');
  }
  const bytes = cryptoApi.getRandomValues(new Uint8Array(32));
  return btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}


export const otaBoards = [
  {value:'ttgo-lora32-v21', label:'TTGO LoRa32 V2.1', validation:'Validated over RF: direct, relayed and served updates.'},
  {value:'heltec-v3', label:'Heltec V3', validation:'Validated over RF as image depot and serving station.'},
  {value:'qrp-labs-lightgateway-plus', label:'QRP Labs LightGateway Plus', validation:'Updated over RF in the field.'},
  {value:'lilygo-t-beam-1w', label:'LilyGO T-Beam 1W', validation:'Not updated over RF yet.'},
];
export const otaBoard = value => otaBoards.find(board => board.value === value);

export function otaSpreadingFactors(board,profile,separateTarget=false) {
  const ttgoTarget=board==='ttgo-lora32-v21' && (profile!=='normal' || !separateTarget);
  return ttgoTarget ? [7,8,9,10,11,12] : [5,6,7,8,9,10,11,12];
}

export function deltaManifestBytes(text) {
  return Uint8Array.from(atob(text.replaceAll('-', '+').replaceAll('_', '/')), c => c.charCodeAt(0)).buffer;
}

// Creates and signs the patch in Graywolf; nothing is transmitted. baseFile is
// needed only when Graywolf does not hold the firmware the station runs.
export async function createOtaDelta(base, options, firmware, baseFile = null, signal) {
  const params = new URLSearchParams({expected_version: options.expected_version.trim()});
  if (baseFile) {
    const added = await otaRequest(`${base}/delta-base`, {method:'POST', body:baseFile, binary:true, signal});
    params.set('base_sha256', added.base_sha256);
  }
  return otaRequest(`${base}/delta?${params}`, {method:'POST', body:firmware, binary:true, signal});
}

// Why a patch cannot be created yet, or '' when it can.
export function deltaBlocker({firmware, imageDetails, version, versionTooLong, signingKey, unsigned}) {
  if (!firmware) return 'First select the new firmware in the firmware file field at the top of this window.';
  if (!imageDetails) return 'The selected firmware file has not been read, or is not a valid image.';
  if (!version?.trim()) return 'First enter the expected firmware version above.';
  if (versionTooLong) return 'The expected version is too long to be signed.';
  if (!signingKey) return 'Requires the operator signing key: create or restore it above.';
  if (unsigned) return 'Untick Send unsigned: a patch must be signed.';
  return '';
}

// Why a created patch cannot be sent with the current options, or ''.
export function deltaSendBlocker(options, signingKey) {
  if (!signingKey) return 'Requires the operator signing key: create or restore it above.';
  if (options.unsigned) return 'Untick Send unsigned: a patch must be signed.';
  if (Number(options.depot_slot)) return 'Set Destination to Install and activate: a patch cannot be kept in the image depot.';
  if (options.serve_from?.trim()) return 'Clear Served by: Graywolf sends the patch itself.';
  return '';
}

export function deltaText(delta) {
  const size = `Patch: ${delta.patch_size} bytes, ${Math.round(100 * delta.patch_size / delta.image_size)}% of the ${delta.image_size}-byte image.`;
  if (!delta.fits) return `${size} It does not fit in the ${delta.room} bytes this board reserves: send the complete image.`;
  return `${size} It fits in the ${delta.room} bytes this board ${delta.needs_p2 ? 'reserves with partition table P2' : 'has in one image depot slot'}.`;
}

export function otaPreflightPath(base,options,delta=null){
 const params=new URLSearchParams({expected_version:options.expected_version.trim()});
 if(delta!==null){
   if(delta.byteLength!==168) throw new Error('Select a 168-byte signed delta manifest.');
   const text=btoa(String.fromCharCode(...new Uint8Array(delta)));
   params.set('delta_manifest',text.replaceAll('+','-').replaceAll('/','_'));
 }
 return `${base}/preflight?${params}`;
}

// Further relays after the first one, nearest first: "CALL[:RFNAME], ...".
// RFNAME is the on-air (tactical) name when it differs from the Callsign-SSID.
// The operator names relays as heard on the air; Graywolf resolves each signed
// identity from that relay's control key when the settings are saved.
export function relayName(settings) {
  return settings?.relay_recipient || settings?.via || '';
}
export function formatRelayNames(chain) {
  return (chain || []).map(h => h.recipient || h.callsign).join(', ');
}
export function formatRelayChain(chain) {
  return (chain || []).map(h => h.recipient && h.recipient !== h.callsign ? `${h.callsign}:${h.recipient}` : h.callsign).join(', ');
}
export function parseRelayChain(text) {
  return String(text || '').split(',').map(item => item.trim().toUpperCase()).filter(Boolean).map(item => {
    const [callsign, recipient = ''] = item.split(':').map(part => part.trim());
    return recipient && recipient !== callsign ? {callsign, recipient} : {callsign};
  });
}

// Operator key that signs radio update manifests. The export is the only
// copy of its secret outside Graywolf: it downloads as a file to keep offline.
export async function otaSigningKeyExport() {
  const headers = {};
  const token = getBearerToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await fetch('/api/radio-ota-signing-key/export', {credentials: 'same-origin', headers, cache: 'no-store'});
  if (!res.ok) {
    let message = `HTTP ${res.status}`;
    try { message = (await res.json())?.error || message; } catch { /* not JSON */ }
    throw new Error(message);
  }
  return res.blob();
}

// A manifest holds at most 24 version characters; longer is refused, not cut.
export const manifestVersionMax = 24;

export function manifestText(job) {
  if (job?.delta_base_sha256 && !job.patch_size) return `Delta manifest verified by Graywolf (key ${job.signed_key_id}). Required running SHA-256: ${job.delta_base_sha256}`;
  if (!job) return '';
  if (job.patch_size) {
    const patch = `Signed patch of ${job.patch_size} bytes (key ${job.signed_key_id})`;
    return `${patch}, ${job.manifest_accepted ? 'verified' : 'not yet verified'} by the station. Base SHA-256: ${job.delta_base_sha256}`;
  }
  if (job.manifest_accepted) return `Signed manifest (key ${job.signed_key_id}) verified by the station`;
  if (job.manifest_unsupported) return 'Station firmware predates signed manifests: image sent unsigned';
  if (job.signed_key_id) return `Signed manifest (key ${job.signed_key_id}) not yet verified`;
  return 'Unsigned image';
}
