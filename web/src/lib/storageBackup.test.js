import { describe, it, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import {
  backupPasswordProblem,
  canProtectBackup,
  defaultBackupFilename,
  exportBackup,
  isCancelledError,
  restoreBackup,
} from './storageBackup.js';

const origFetch = globalThis.fetch;
const origBridge = globalThis.GraywolfWebInterface;
const origCb = globalThis.__backupSaveResult;

afterEach(() => {
  globalThis.fetch = origFetch;
  if (origBridge === undefined) delete globalThis.GraywolfWebInterface;
  else globalThis.GraywolfWebInterface = origBridge;
  if (origCb === undefined) delete globalThis.__backupSaveResult;
  else globalThis.__backupSaveResult = origCb;
});

describe('storageBackup', () => {
  it('formats deterministic UTC backup filename', () => {
    const d = new Date(Date.UTC(2026, 10, 26, 4, 5, 6));
    assert.equal(defaultBackupFilename(d), 'graywolf-backup-20261126-040506.zip');
  });

  it('uses Android WebView bridge when saveBackup is present', async () => {
    let called = null;
    globalThis.GraywolfWebInterface = {
      saveBackup(includeHistory, filename, cbId) {
        called = { includeHistory, filename, cbId };
        queueMicrotask(() => globalThis.__backupSaveResult(cbId, true, ''));
      },
    };
    const res = await exportBackup({ includeHistory: true });
    assert.equal(res.via, 'android');
    assert.equal(called.includeHistory, true);
    assert.match(called.filename, /^graywolf-backup-\d{8}-\d{6}\.zip$/);
  });

  it('propagates cancellation cleanly from Android bridge', async () => {
    globalThis.GraywolfWebInterface = {
      saveBackup(_includeHistory, _filename, cbId) {
        queueMicrotask(() => globalThis.__backupSaveResult(cbId, false, 'cancelled'));
      },
    };
    await assert.rejects(() => exportBackup(), (err) => isCancelledError(err));
  });

  it('sends the export password in the request body, never in the address', async () => {
    const calls = [];
    globalThis.fetch = async (url, options) => {
      calls.push([url, options]);
      return { ok: false, status: 400, json: async () => ({ error: 'stop here' }) };
    };
    await assert.rejects(() => exportBackup({ includeHistory: true, password: 'correct horse' }), /stop here/);
    const [[url, options]] = calls;
    assert.equal(url, '/api/storage/backup');
    assert.equal(options.method, 'POST');
    assert.deepEqual(JSON.parse(options.body), { password: 'correct horse', include_history: true });
  });

  it('refuses a password on the Android bridge instead of dropping it', async () => {
    let saved = false;
    globalThis.GraywolfWebInterface = { saveBackup() { saved = true; } };
    assert.equal(canProtectBackup(), false);
    await assert.rejects(() => exportBackup({ password: 'correct horse' }), /not available on Android/);
    assert.equal(saved, false);
  });

  it('checks the password before exporting', () => {
    assert.match(backupPasswordProblem('short', 'short'), /at least 8/);
    assert.match(backupPasswordProblem('correct horse', 'correct house'), /differ/);
    assert.equal(backupPasswordProblem('correct horse', 'correct horse'), '');
  });

  it('sends the password of a protected backup with the file', async () => {
    let form;
    globalThis.fetch = async (_url, options) => {
      form = options.body;
      return { ok: true, status: 200, json: async () => ({ staged: true }) };
    };
    await restoreBackup(new Blob(['x']), 'correct horse');
    assert.equal(form.get('password'), 'correct horse');
  });

  it('rejects restore when no file is provided', async () => {
    await assert.rejects(() => restoreBackup(null), /Choose a backup/);
  });

  it('surfaces backend validation error on restore', async () => {
    globalThis.fetch = async () => ({
      ok: false,
      status: 400,
      json: async () => ({ error: 'invalid config database: bad header' }),
    });
    await assert.rejects(
      () => restoreBackup(new Blob(['bad'], { type: 'application/octet-stream' })),
      /bad header/,
    );
  });
});
