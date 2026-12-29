import test from 'node:test';
import assert from 'node:assert/strict';
import { REMOTE_SETTINGS, REMOTE_SECTIONS, answerValue, valueText, findSetting, readCommand, setCommands, fingerprint, signingKeyCommands, MAX_COMMAND_LENGTH, settingsState, firmwareVersion, acceptsSigningKey } from './remoteConfig.js';

test('every setting fits a command', () => {
  for (const s of REMOTE_SETTINGS) {
    assert.ok(`CFG=${s.name.toUpperCase()}+,x`.length <= MAX_COMMAND_LENGTH, s.name);
  }
});

test('read and numeric set commands', () => {
  assert.equal(readCommand('lora.txFormat'), 'CFG=LORA.TXFORMAT,?');
  assert.deepEqual(setCommands(findSetting('lora.txformat'), ' 2 '), ['CFG=LORA.TXFORMAT,2']);
});

test('long text is split without trailing spaces and keeps its case', () => {
  const s = findSetting('beacon.comment');
  const value = 'Le Carla Bayle 09 iGate LoRa APRS F5ZTO-13 relais';
  const commands = setCommands(s, value);
  assert.ok(commands.length > 1);
  assert.ok(commands[0].startsWith('CFG=BEACON.COMMENT,Le Carla'));
  let rebuilt = '';
  for (const [i, c] of commands.entries()) {
    assert.ok(c.length <= MAX_COMMAND_LENGTH);
    assert.ok(!c.endsWith(' '));
    rebuilt += c.slice((i ? 'CFG=BEACON.COMMENT+,' : 'CFG=BEACON.COMMENT,').length);
  }
  assert.equal(rebuilt, value);
});

test('text checks', () => {
  const s = findSetting('beacon.symbol');
  assert.throws(() => setCommands(s, 'ab'));
  assert.throws(() => setCommands(findSetting('beacon.comment'), 'a:b'));
  assert.deepEqual(setCommands(findSetting('beacon.comment'), ''), ['CFG=BEACON.COMMENT,']);
});

test('fingerprint matches FNV-1a', () => {
  assert.equal(fingerprint(''), '811C9DC5');
  assert.equal(fingerprint('a'), 'E40C292C');
});

test('signing key is sent in two commands', () => {
  const key = 'abcdefghijklmnopqrstuvWXYZ0123456789-_ABCDE';
  const [a, b] = signingKeyCommands(2, 255, key);
  assert.equal(a, 'KEY=2,255,A,abcdefghijklmnopqrstuv');
  assert.equal(b, 'KEY=2,255,B,WXYZ0123456789-_ABCDE');
  assert.ok(a.length <= MAX_COMMAND_LENGTH && b.length <= MAX_COMMAND_LENGTH);
  assert.throws(() => signingKeyCommands(3, 1, key));
  assert.throws(() => signingKeyCommands(1, 1, key.slice(1)));
});

test('every setting has a section and a label', () => {
  for (const s of REMOTE_SETTINGS) assert.ok(s.section && s.label, s.name);
  assert.ok(REMOTE_SECTIONS.includes('LoRa'));
});

test('answers and values', () => {
  const s = findSetting('lora.txFormat');
  assert.equal(answerValue(s, 'lora.txFormat=2 *ab*'), '2');
  assert.equal(answerValue(findSetting('lora.power'), 'lora.power=19 LINK AFTER COMMIT+RESTART *hc*'), '19');
  assert.equal(answerValue(s, 'KEY OPTIONAL *ay*'), null);
  assert.equal(valueText(findSetting('beacon.sendViaRF'), true), '1');
  assert.equal(valueText(findSetting('tnc.kissProtocol'), '0'), '0');
  assert.equal(valueText(findSetting('tnc.kissProtocol'), '1'), '1');
});

test('changes not saved and radio change not confirmed', () => {
  let id = 0;
  const out = (command) => ({ id: ++id, direction: 'out', text: `!RC1:A:6V:${command}:dfv-pUj9KwIeukOQ` });
  const inp = (text) => ({ id: ++id, direction: 'in', text: `${text} *sp*` });
  const list = [out('CFG=OTHER.REBOOTMODETIME,?'), inp('other.rebootModeTime=12')];
  assert.deepEqual(settingsState(list), { unsaved: [], confirm: false });
  list.push(out('CFG=OTHER.REBOOTMODETIME,6'));
  assert.deepEqual(settingsState(list).unsaved, []);
  list.push(inp('other.rebootModeTime=6'));
  assert.deepEqual(settingsState(list), { unsaved: ['Periodic reboot interval (hours)'], confirm: false });
  list.push(inp('CFG NOTHING TO CONFIRM'));
  assert.equal(settingsState(list).unsaved.length, 1);
  list.push(out('COMMIT'), inp('New Config Saved'));
  assert.deepEqual(settingsState(list), { unsaved: [], confirm: false });
  list.push(out('CFG=LORA.POWER,19'), inp('lora.power=19 LINK AFTER COMMIT+RESTART'), out('COMMIT'), inp('New Config Saved, radio link after RESTART'));
  assert.deepEqual(settingsState([...list].reverse()), { unsaved: [], confirm: true });
  list.push(out('RESTART'), inp('Restarting'));
  assert.equal(settingsState(list).confirm, true);
  list.push(out('CFG=CONFIRM'), inp('CFG CONFIRMED'));
  assert.equal(settingsState(list).confirm, false);
  list.push(out('CFG=LORA.POWER,99'), inp('CFG RANGE'), out('CFG=BEACON.COMMENT,a'), inp('beacon.comment=a'), out('RESTART'), inp('Restarting'));
  assert.deepEqual(settingsState(list), { unsaved: [], confirm: false });
});

test('the signing key needs firmware OTA2.4', () => {
  const answer = (v) => firmwareVersion(`CA2RXU_LoRa_iGate v${v} 2026-12-15 17:14:38 UTC *rw*`);
  assert.deepEqual(answer('4.0.2RXT-OTA2.3'), { version: '4.0.2RXT-OTA2.3', ota: [2, 3] });
  for (const v of ['4.0.2RXT-OTA2.4', '4.0.2RXT-OTA2.6-P2', '4.0.2RXT-OTA2.11', '4.0.2RXT-OTA3.0']) {
    assert.equal(acceptsSigningKey(answer(v)), true, v);
  }
  for (const v of ['4.0.2RXT-OTA2.2', '4.0.2RXT-OTA2.3', '4.0.2RXT', '4.0.2']) {
    assert.equal(acceptsSigningKey(answer(v)), false, v);
  }
  assert.equal(firmwareVersion('AUTH FAILED *tl*'), null);
  assert.equal(firmwareVersion('?APRSV ?APRSP ?APRSL ?APRSSR ?EM=? ?TX=?  *bd*'), null);
});
