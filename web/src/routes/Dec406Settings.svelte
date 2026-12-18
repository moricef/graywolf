<script>
  import { onMount } from 'svelte';
  import { Box, Button, Input } from '@chrissnell/chonky-ui';
  import PageHeader from '../components/PageHeader.svelte';

  let enabled = $state(false);
  let udpAddr = $state('127.0.0.1:4060');
  let scannerEnabled = $state(false);
  let scannerPath = $state('');
  let freqStart = $state(406.0);
  let freqEnd = $state(406.1);
  let gainAuto = $state(true);
  let gain = $state(20);
  let ppm = $state(0);
  let station = $state('');
  let smtpServer = $state('');
  let smtpUser = $state('');
  let smtpPassword = $state('');
  let smtpPasswordSet = $state(false);
  let recipients = $state('');
  let log = $state([]);
  let timer;
  let status = $state(null);
  let loading = $state(true);
  let saving = $state(false);
  let error = $state('');
  let saved = $state(false);

  onMount(() => {
    load();
    timer = setInterval(refresh, 3000);
    return () => clearInterval(timer);
  });

  // status and decoder output only: the form is left as the user edits it
  async function refresh() {
    try {
      const [s, l] = await Promise.all([
        fetch('/api/dec406-settings', { credentials: 'same-origin' }),
        fetch('/api/dec406-scanner/log', { credentials: 'same-origin' }),
      ]);
      if (s.ok) status = await s.json();
      if (l.ok) log = (await l.json()) ?? [];
    } catch {
      // the next refresh will tell
    }
  }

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
    scannerEnabled = body.scanner_enabled;
    scannerPath = body.scanner_path;
    freqStart = body.freq_start_mhz;
    freqEnd = body.freq_end_mhz;
    gainAuto = body.gain < 0;
    if (body.gain >= 0) gain = body.gain;
    ppm = body.ppm;
    station = body.station;
    smtpServer = body.smtp_server;
    smtpUser = body.smtp_user;
    smtpPasswordSet = body.smtp_password_set;
    smtpPassword = '';
    recipients = body.recipients;
  }

  async function save() {
    saving = true;
    saved = false;
    try {
      const response = await fetch('/api/dec406-settings', {
        method: 'PUT',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          enabled: enabled || scannerEnabled,
          udp_addr: udpAddr.trim(),
          scanner_enabled: scannerEnabled,
          scanner_path: scannerPath.trim(),
          freq_start_mhz: Number(freqStart),
          freq_end_mhz: Number(freqEnd),
          gain: gainAuto ? -1 : Number(gain),
          ppm: Number(ppm),
          station: station.trim(),
          smtp_server: smtpServer.trim(),
          smtp_user: smtpUser.trim(),
          smtp_password: smtpPassword,
          recipients: recipients.trim(),
        }),
      });
      if (!response.ok) throw new Error((await response.text()) || `HTTP ${response.status}`);
      show(await response.json());
      error = '';
      saved = true;
      setTimeout(refresh, 1500);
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

<Box title="Decoder">
  <form class="config" onsubmit={(event) => { event.preventDefault(); save(); }}>
    <label class="check">
      <input type="checkbox" bind:checked={scannerEnabled} disabled={loading} />
      Run the dec406_scan decoder from graywolf
    </label>
    <label for="dec406-path">dec406_scan program</label>
    <Input id="dec406-path" bind:value={scannerPath} disabled={loading} placeholder="empty: the installed /usr/bin/dec406_scan" />
    <div class="row">
      <div><label for="dec406-f1">Band start (MHz)</label><Input id="dec406-f1" type="number" step="0.001" bind:value={freqStart} disabled={loading} /></div>
      <div><label for="dec406-f2">Band end (MHz)</label><Input id="dec406-f2" type="number" step="0.001" bind:value={freqEnd} disabled={loading} /></div>
    </div>
    <div class="row">
      <div>
        <label class="check"><input type="checkbox" bind:checked={gainAuto} disabled={loading} /> Automatic gain</label>
        {#if !gainAuto}<Input type="number" bind:value={gain} disabled={loading} />{/if}
      </div>
      <div><label for="dec406-ppm">Frequency correction (ppm)</label><Input id="dec406-ppm" type="number" bind:value={ppm} disabled={loading} /></div>
    </div>
    <label for="dec406-station">Station name</label>
    <Input id="dec406-station" bind:value={station} disabled={loading} placeholder="e.g. F4XXX-home" />
    <div class="actions">
      <Button variant="primary" type="submit" disabled={loading || saving}>{saving ? 'Saving…' : 'Save'}</Button>
    </div>
    <p class="hint">Turning the decoder on also turns reception on.</p>
  </form>
</Box>

<Box title="Alert mails">
  <form class="config" onsubmit={(event) => { event.preventDefault(); save(); }}>
    <label for="dec406-smtp">SMTP server (host:port)</label>
    <Input id="dec406-smtp" bind:value={smtpServer} disabled={loading} placeholder="smtp.example.org:587" />
    <label for="dec406-smtp-user">Account</label>
    <Input id="dec406-smtp-user" bind:value={smtpUser} disabled={loading} autocomplete="off" />
    <label for="dec406-smtp-pass">Password</label>
    <Input id="dec406-smtp-pass" type="password" bind:value={smtpPassword} disabled={loading} autocomplete="new-password"
           placeholder={smtpPasswordSet ? 'unchanged' : ''} />
    <label for="dec406-rcpt">Recipients (comma separated)</label>
    <Input id="dec406-rcpt" bind:value={recipients} disabled={loading} placeholder="a@example.org,b@example.org" />
    <div class="actions">
      <Button variant="primary" type="submit" disabled={loading || saving}>{saving ? 'Saving…' : 'Save'}</Button>
    </div>
    <p class="hint">The decoder mails an alertable beacon heard twice on a distress channel. No SMTP server: no mail.</p>
  </form>
</Box>

<Box title="Status">
  {#if !status?.enabled}
    <p class="hint">Reception off.</p>
  {:else if status.listening}
    <p class="healthy">Listening on {status.udp_addr}.</p>
  {:else}
    <p class="failed">Not listening on {status.udp_addr}: {status.error}</p>
  {/if}
  {#if status?.scanner_enabled}
    {#if status.scanner?.running}
      <p class="healthy">Decoder running (pid {status.scanner.pid}) since {new Date(status.scanner.started_at).toLocaleString()}{status.scanner.restarts ? `, restarted ${status.scanner.restarts} time(s)` : ''}.</p>
    {:else}
      <p class="failed">Decoder not running{status.scanner?.last_exit ? `: ${status.scanner.last_exit}` : ''}.</p>
    {/if}
  {:else}
    <p class="hint">Decoder not run by graywolf.</p>
  {/if}
  {#if log.length}
    <p class="hint">Decoder output (last {log.length} lines):</p>
    <pre class="log">{log.slice(-40).join('\n')}</pre>
  {/if}
</Box>

<style>
  .config { display: grid; gap: 8px; max-width: 520px; }
  .check { display: flex; align-items: center; gap: 8px; }
  .row { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
  .log { max-height: 320px; overflow-y: auto; white-space: pre-wrap; font-size: 12px; }
  .actions { display: flex; justify-content: flex-end; }
  .hint, .saved { margin: 4px 0 0; font-size: 13px; color: var(--text-muted); }
  .saved, .healthy { color: #2fbf71; }
  .failed { color: var(--color-danger, #ff6b6b); }
  .error { margin-bottom: 12px; padding: 10px 12px; color: var(--color-danger, #ff6b6b); border: 1px solid currentColor; border-radius: 6px; }
  pre { margin: 6px 0; padding: 8px 10px; overflow-x: auto; font-size: 13px; border: 1px solid var(--border-subtle, rgba(255,255,255,.12)); border-radius: 6px; }
</style>
