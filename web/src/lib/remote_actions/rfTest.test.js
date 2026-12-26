import test from 'node:test';
import assert from 'node:assert/strict';
import { burstCommand, rfTestState, secondsLeft } from './rfTest.js';

const T0 = Date.parse('2026-12-26T18:00:00Z');
const at = (s) => new Date(T0 + s * 1000).toISOString();
let id = 0;
const out = (command, s) => ({ id: ++id, direction: 'out', text: `!RC1:A:5F:${command}:dfv-pUj9KwIeukOQ`, created_at: at(s) });
const inp = (text, s) => ({ id: ++id, direction: 'in', text: `${text} *yk*`, created_at: at(s) });
const phase = (list, s) => rfTestState(list, T0 + s * 1000).phase;

test('command and its limits', () => {
  assert.equal(burstCommand(5, '10', 30), 'TEST=BURST,5,10,30');
  assert.ok(burstCommand(180, 180, 180).length <= 41);
  for (const bad of [[0, 10, 30], [5, '', 30], [5, 10, 181], [5, 1.5, 30], ['x', 10, 30], [31, 10, 30]]) {
    assert.throws(() => burstCommand(...bad));
  }
});

test('complete test', () => {
  const list = [out('TEST=BURST,5,10,30', 0)];
  assert.equal(phase(list, 1), 'start-requested');
  list.push(inp('TEST BURST 5/10 TOTAL=30', 5));
  assert.equal(phase(list, 6), 'running');
  assert.equal(secondsLeft(rfTestState(list, T0 + 6000), T0 + 6000), 44);
  list.push(inp('TEST ON LEFT=12 FRAMES=4', 20));
  assert.equal(secondsLeft(rfTestState(list, T0 + 20000), T0 + 20000), 12);
  assert.equal(phase(list, 40), 'ended');
});

test('a requested stop is confirmed only by the station', () => {
  const list = [out('TEST=BURST,5,10,180', 0), inp('TEST BURST 5/10 TOTAL=180', 5), out('TEST=STOP', 20)];
  assert.equal(phase(list, 21), 'stop-requested');
  list.push(inp('TEST ON LEFT=150 FRAMES=9', 25));
  assert.equal(phase(list, 26), 'stop-requested');
  assert.equal(phase([...list, inp('TEST STOPPED', 30)], 31), 'stopped');
  assert.equal(phase([...list, inp('TEST NOT RUNNING', 30)], 31), 'not-running');
  // Never answered: still not confirmed after the expected end.
  assert.equal(phase(list, 1000), 'stop-requested');
});

test('refusal, other messages, order', () => {
  assert.equal(phase([out('TEST=BURST,5,10,30', 0), inp('TEST MIN OFF=11', 4)], 5), 'refused');
  assert.equal(phase([out('TX=OFF', 0), inp('TX=OFF', 1), inp('Test 73', 2)], 5), 'none');
  const list = [out('TEST=BURST,5,10,30', 0), inp('TEST BURST 5/10 TOTAL=30', 5), out('TEST=STOP', 9), inp('TEST STOPPED', 12)];
  assert.equal(phase([...list].reverse(), 13), 'stopped');
});
