import test from 'node:test';
import assert from 'node:assert/strict';
import { weatherExpired } from './weather-expiry-core.js';

test('weather expires at the date given by the server', () => {
  const weather = { temperature: 51, expires_at: '2026-01-01T12:00:00Z' };
  assert.equal(weatherExpired(weather, Date.parse('2026-01-01T11:59:59Z')), false);
  assert.equal(weatherExpired(weather, Date.parse('2026-01-01T12:00:00Z')), true);
});

test('a station without weather has nothing to expire', () => {
  assert.equal(weatherExpired(undefined, 0), false);
  assert.equal(weatherExpired({ temperature: 51 }, 0), false);
});
