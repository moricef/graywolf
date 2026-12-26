// Transmission test of a CA2RXU iGate (TEST=BURST/STOP/?): commands and
// state of the test, deduced from the messages of the conversation.

export const RF_TEST_LIMITS = {
  on: { min: 1, max: 180, initial: 5 },
  off: { min: 1, max: 180, initial: 10 },
  total: { min: 1, max: 180, initial: 30 },
};

export function burstCommand(on, off, total) {
  const values = { on, off, total };
  for (const [name, limit] of Object.entries(RF_TEST_LIMITS)) {
    const n = Number(values[name]);
    if (String(values[name]).trim() === '' || !Number.isInteger(n) || n < limit.min || n > limit.max) {
      throw new Error(`Enter whole seconds from ${limit.min} to ${limit.max}`);
    }
    values[name] = n;
  }
  if (values.on > values.total) throw new Error('A burst cannot last longer than the whole test');
  return `TEST=BURST,${values.on},${values.off},${values.total}`;
}

const time = (m) => Date.parse(m.received_at || m.sent_at || m.created_at || '') || 0;

// The station starts only once its answer has been sent and repeated.
const START_DELAY_MS = 15000;

// Messages of one conversation, any order. Returns { phase, text, endsAt }:
//   none, start-requested, running, stop-requested, stopped, not-running (said by
// the station), ended (deduced from the time), refused.
// endsAt (ms) is the latest expected end; the station keeps the exact time.
export function rfTestState(list, now = Date.now()) {
  let state = { phase: 'none', text: '', endsAt: 0 };
  for (const m of [...list].sort((a, b) => a.id - b.id)) {
    const text = String(m.text ?? '');
    if (m.direction === 'out') {
      const command = /^!RC1:[^:]+:[^:]+:TEST=([^:]+):/.exec(text)?.[1];
      if (command === 'STOP') state = { ...state, phase: 'stop-requested' };
      else if (command?.startsWith('BURST') && !['running', 'stop-requested'].includes(state.phase)) {
        state = { phase: 'start-requested', text: '', endsAt: 0 };
      }
      continue;
    }
    if (!text.startsWith('TEST ')) continue;
    const answer = text.replace(/\s*\*[a-z]{2}\*\s*$/, '');
    const started = /^TEST BURST \d+\/\d+ TOTAL=(\d+)$/.exec(answer);
    const left = /^TEST ON LEFT=(\d+) /.exec(answer);
    if (started || left || answer === 'TEST STARTING') {
      // An answer sent before the stop reached the station proves nothing.
      const phase = state.phase === 'stop-requested' ? 'stop-requested' : 'running';
      const endsAt = started ? time(m) + START_DELAY_MS + Number(started[1]) * 1000
        : left ? time(m) + Number(left[1]) * 1000 : state.endsAt;
      state = { phase, text: answer, endsAt };
    } else if (answer === 'TEST STOPPED') {
      state = { phase: 'stopped', text: answer, endsAt: 0 };
    } else if (answer === 'TEST OFF' || answer === 'TEST NOT RUNNING') {
      state = { phase: 'not-running', text: answer, endsAt: 0 };
    } else {
      state = { phase: 'refused', text: answer, endsAt: 0 };
    }
  }
  if (state.phase === 'running' && state.endsAt && now >= state.endsAt) state = { ...state, phase: 'ended' };
  return state;
}

export function secondsLeft(state, now = Date.now()) {
  return state.endsAt > now ? Math.ceil((state.endsAt - now) / 1000) : 0;
}
