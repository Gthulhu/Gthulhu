import assert from 'node:assert/strict';
import test from 'node:test';
import {
  RECONNECT_BASE_MS,
  RECONNECT_MAX_MS,
  reconnectDelay,
} from './reconnectBackoff.js';

test('backoff starts at 1s and doubles exponentially up to 30s', () => {
  const noJitter = () => 0.5;
  assert.equal(reconnectDelay(0, noJitter), RECONNECT_BASE_MS);
  assert.equal(reconnectDelay(1, noJitter), 2000);
  assert.equal(reconnectDelay(2, noJitter), 4000);
  assert.equal(reconnectDelay(3, noJitter), 8000);
  assert.equal(reconnectDelay(4, noJitter), 16000);
  assert.equal(reconnectDelay(5, noJitter), RECONNECT_MAX_MS);
  assert.equal(reconnectDelay(20, noJitter), RECONNECT_MAX_MS);
});

test('jitter stays within ±20% and respects the 30s cap', () => {
  assert.equal(reconnectDelay(0, () => 0), 800);
  assert.equal(reconnectDelay(0, () => 1), 1200);
  assert.equal(reconnectDelay(3, () => 0), 6400);
  assert.equal(reconnectDelay(3, () => 1), 9600);
  for (let attempt = 0; attempt < 10; attempt += 1) {
    for (const random of [0, 0.25, 0.5, 0.75, 1]) {
      const delay = reconnectDelay(attempt, () => random);
      assert.ok(delay >= 0 && delay <= RECONNECT_MAX_MS);
    }
  }
});

test('invalid attempts and random values are handled safely', () => {
  assert.equal(reconnectDelay(-5, () => 0.5), 1000);
  assert.equal(reconnectDelay(Number.NaN, () => 0.5), 1000);
  assert.ok(reconnectDelay(1, () => Number.NaN) > 0);
});
