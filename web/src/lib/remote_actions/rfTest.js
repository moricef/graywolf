// Transmission test of a CA2RXU iGate (TEST=BURST/STOP/?): commands and
// state of the test, deduced from the messages of the conversation.

export const RF_TEST_LIMITS = {
  on: { min: 1, max: 10, initial: 5 },
  off: { min: 1, max: 300, initial: 10 },
  total: { min: 1, max: 300, initial: 30 },
};
export const RF_TEST_BANDWIDTHS = [
  { value: '62', label: '62.5 kHz' }, { value: '125', label: '125 kHz' },
  { value: '250', label: '250 kHz' }, { value: '500', label: '500 kHz' },
];
export const RF_TEST_SFS = [5, 6, 7, 8, 9, 10, 11, 12];
// A signed command fits in a silence of 10 s even in SF12.
export const RF_TEST_SAFE_OFF = 10;

// radio: null for the usual setting, or { mhz, bandwidth, sf }.
export function burstCommand(on, off, total, radio = null) {
  const values = { on, off, total };
  for (const [name, limit] of Object.entries(RF_TEST_LIMITS)) {
    const n = Number(values[name]);
    if (String(values[name]).trim() === '' || !Number.isInteger(n) || n < limit.min || n > limit.max) {
      throw new Error(`Enter whole seconds from ${limit.min} to ${limit.max}`);
    }
    values[name] = n;
  }
  if (values.on > values.total) throw new Error('A burst cannot last longer than the whole test');
  const command = `TEST=BURST,${values.on},${values.off},${values.total}`;
  if (!radio) return command;
  const mhz = String(radio.mhz ?? '').trim().replace(',', '.');
  if (!/^\d{3,4}(\.\d{1,3})?$/.test(mhz)) throw new Error('Enter the frequency in MHz, such as 433.775');
  if (!RF_TEST_BANDWIDTHS.some((b) => b.value === String(radio.bandwidth))) throw new Error('Choose a bandwidth');
  if (!RF_TEST_SFS.includes(Number(radio.sf))) throw new Error('Choose a spreading factor');
  return `${command},${Math.round(Number(mhz) * 1000)},${radio.bandwidth},${Number(radio.sf)}`;
}

const time = (m) => Date.parse(m.received_at || m.sent_at || m.created_at || '') || 0;

// The station starts only once its answer has been sent and repeated.
const START_DELAY_MS = 15000;

// Messages of one conversation, any order. Returns { phase, text, endsAt }:
//   none, start-requested, running, stop-requested, stopped, not-running (said by
// the station), ended (deduced from the time), refused.
// endsAt (ms) is the latest expected end; the station keeps the exact time.
// noStop: the station said that no command can reach it during the test.
export function rfTestState(list, now = Date.now()) {
  let state = { phase: 'none', text: '', endsAt: 0, noStop: false };
  for (const m of [...list].sort((a, b) => a.id - b.id)) {
    const text = String(m.text ?? '');
    if (m.direction === 'out') {
      const command = /^!RC1:[^:]+:[^:]+:TEST=([^:]+):/.exec(text)?.[1];
      if (command === 'STOP') state = { ...state, phase: 'stop-requested' };
      else if (command?.startsWith('BURST') && !['running', 'stop-requested'].includes(state.phase)) {
        state = { phase: 'start-requested', text: '', endsAt: 0, noStop: false };
      }
      continue;
    }
    if (!text.startsWith('TEST ')) continue;
    const answer = text.replace(/\s*\*[a-z]{2}\*\s*$/, '');
    const started = /^TEST BURST \d+\/\d+ TOTAL=(\d+)( NO REMOTE STOP)?$/.exec(answer);
    const left = /^TEST ON LEFT=(\d+) /.exec(answer);
    if (started || left || answer === 'TEST STARTING') {
      // An answer sent before the stop reached the station proves nothing.
      const phase = state.phase === 'stop-requested' ? 'stop-requested' : 'running';
      const endsAt = started ? time(m) + START_DELAY_MS + Number(started[1]) * 1000
        : left ? time(m) + Number(left[1]) * 1000 : state.endsAt;
      state = { phase, text: answer, endsAt, noStop: started ? !!started[2] : state.noStop };
    } else if (answer === 'TEST STOPPED') {
      state = { phase: 'stopped', text: answer, endsAt: 0, noStop: false };
    } else if (answer === 'TEST OFF' || answer === 'TEST NOT RUNNING') {
      state = { phase: 'not-running', text: answer, endsAt: 0, noStop: false };
    } else {
      state = { phase: 'refused', text: answer, endsAt: 0, noStop: false };
    }
  }
  if (state.phase === 'running' && state.endsAt && now >= state.endsAt) state = { ...state, phase: 'ended' };
  return state;
}

export function secondsLeft(state, now = Date.now()) {
  return state.endsAt > now ? Math.ceil((state.endsAt - now) / 1000) : 0;
}
