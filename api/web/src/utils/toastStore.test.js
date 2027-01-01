import assert from 'node:assert/strict';
import test from 'node:test';
import {
  MAX_TOAST_ENTRIES,
  MAX_VISIBLE_TOASTS,
  TOAST_DURATION_MS,
  initialToastState,
  selectVisibleToasts,
  toastReducer,
  toastDurationMs,
} from './toastStore.js';

function notify(state, notification, now = 0, random = 0.5) {
  return toastReducer(state, {
    type: 'notify',
    notification,
    now,
    random,
  });
}

test('durations are 5s for info/success, 10s for warning and persistent for errors', () => {
  assert.equal(TOAST_DURATION_MS.info, 5000);
  assert.equal(TOAST_DURATION_MS.success, 5000);
  assert.equal(TOAST_DURATION_MS.warning, 10000);
  assert.equal(TOAST_DURATION_MS.error, null);

  let state = initialToastState();
  state = notify(state, { type: 'info', message: 'info' }, 1000);
  state = notify(state, { type: 'success', message: 'ok' }, 1000);
  state = notify(state, { type: 'warning', message: 'warn' }, 1000);
  state = notify(state, { type: 'error', message: 'err' }, 1000);
  const [info, success, warning, error] = state.entries;
  assert.equal(info.expiresAt, 6000);
  assert.equal(success.expiresAt, 6000);
  assert.equal(warning.expiresAt, 11000);
  assert.equal(error.expiresAt, null);
  assert.equal(toastDurationMs('warning'), 10000);
});

test('generates unique ids even with identical timestamps and random values', () => {
  let state = initialToastState();
  for (let i = 0; i < 5; i += 1) {
    state = notify(state, { type: 'info', message: `msg ${i}` }, 1234, 0.25);
  }
  const ids = state.entries.map((entry) => entry.id);
  assert.equal(new Set(ids).size, 5);
  for (const id of ids) {
    assert.match(id, /^toast-\d+-/);
  }
});

test('keeps at most 50 entries, dropping the oldest', () => {
  let state = initialToastState();
  for (let i = 0; i < 55; i += 1) {
    state = notify(state, {
      type: 'info',
      message: `msg ${i}`,
      eventType: 'resource.changed',
      nodeId: `node-${i}`,
    }, i);
  }
  assert.equal(state.entries.length, MAX_TOAST_ENTRIES);
  assert.equal(state.entries[0].message, 'msg 5');
  assert.equal(state.entries.at(-1).message, 'msg 54');
});

test('shows at most 3 active toasts in the viewport, newest first', () => {
  let state = initialToastState();
  for (let i = 0; i < 5; i += 1) {
    state = notify(state, { type: 'info', message: `msg ${i}` }, i * 1000);
  }
  const visible = selectVisibleToasts(state.entries);
  assert.equal(visible.length, MAX_VISIBLE_TOASTS);
  assert.deepEqual(visible.map((t) => t.message), ['msg 4', 'msg 3', 'msg 2']);
  assert.equal(state.entries.length, 5);

  const expired = toastReducer(state, { type: 'expireDue', now: 200000 });
  assert.equal(selectVisibleToasts(expired.entries).length, 0);
  assert.equal(expired.entries.length, 5);
});

test('groups repeats for the same event type + node, incrementing counter and refreshing time', () => {
  let state = initialToastState();
  state = notify(state, {
    type: 'warning',
    message: 'restart 1',
    eventType: 'scheduler.restarted',
    nodeId: 'node-1',
  }, 1000);
  state = notify(state, {
    type: 'warning',
    message: 'restart 2',
    eventType: 'scheduler.restarted',
    nodeId: 'node-1',
  }, 4000);
  assert.equal(state.entries.length, 1);
  assert.equal(state.entries[0].count, 2);
  assert.equal(state.entries[0].message, 'restart 2');
  assert.equal(Date.parse(state.entries[0].timestamp), 4000);
  assert.equal(state.entries[0].expiresAt, 14000);

  state = notify(state, {
    type: 'warning',
    message: 'restart other node',
    eventType: 'scheduler.restarted',
    nodeId: 'node-2',
  }, 5000);
  assert.equal(state.entries.length, 2);
});

test('reopens an existing drawer entry when a repeat arrives after auto-close', () => {
  let state = initialToastState();
  state = notify(state, {
    type: 'warning',
    message: 'restart',
    eventType: 'scheduler.restarted',
    nodeId: 'node-1',
  }, 0);
  state = toastReducer(state, { type: 'expireDue', now: 10000 });
  assert.equal(state.entries[0].active, false);
  state = notify(state, {
    type: 'warning',
    message: 'restart again',
    eventType: 'scheduler.restarted',
    nodeId: 'node-1',
  }, 20000);
  assert.equal(state.entries.length, 1);
  assert.equal(state.entries[0].active, true);
  assert.equal(state.entries[0].count, 2);
  assert.equal(state.entries[0].expiresAt, 30000);
});

test('a recovery replaces the matching problem toast and resets the counter', () => {
  let state = initialToastState();
  state = notify(state, {
    type: 'error',
    message: 'entered fallback',
    eventType: 'scheduler.fallback',
    nodeId: 'node-4',
  }, 1000);
  const originalId = state.entries[0].id;
  state = notify(state, {
    type: 'success',
    message: 'left fallback',
    eventType: 'scheduler.fallback',
    nodeId: 'node-4',
  }, 5000);
  assert.equal(state.entries.length, 1);
  assert.equal(state.entries[0].id, originalId);
  assert.equal(state.entries[0].type, 'success');
  assert.equal(state.entries[0].message, 'left fallback');
  assert.equal(state.entries[0].count, 1);
  assert.equal(state.entries[0].expiresAt, 10000);

  state = notify(state, {
    type: 'warning',
    message: 'Decision Maker offline',
    eventType: 'decision_maker.connection',
  }, 6000);
  state = notify(state, {
    type: 'success',
    message: 'Decision Maker online',
    eventType: 'decision_maker.connection',
  }, 7000);
  const decision = state.entries.find((t) => t.eventType === 'decision_maker.connection');
  assert.equal(decision.type, 'success');
  assert.equal(decision.count, 1);
});

test('pause/resume freezes the auto-close timer and errors never expire', () => {
  let state = initialToastState();
  state = notify(state, { type: 'warning', message: 'warn', eventType: 'x' }, 0);
  const id = state.entries[0].id;
  state = toastReducer(state, { type: 'pause', id, now: 4000 });
  assert.equal(state.entries[0].paused, true);
  assert.equal(state.entries[0].expiresAt, null);
  assert.equal(state.entries[0].remainingMs, 6000);

  state = toastReducer(state, { type: 'expireDue', now: 100000 });
  assert.equal(state.entries[0].active, true);

  state = toastReducer(state, { type: 'resume', id, now: 50000 });
  assert.equal(state.entries[0].paused, false);
  assert.equal(state.entries[0].expiresAt, 56000);
  state = toastReducer(state, { type: 'expireDue', now: 55999 });
  assert.equal(state.entries[0].active, true);
  state = toastReducer(state, { type: 'expireDue', now: 56000 });
  assert.equal(state.entries[0].active, false);

  state = notify(state, { type: 'error', message: 'err', eventType: 'y' }, 0);
  state = toastReducer(state, { type: 'expireDue', now: 10 ** 12 });
  assert.equal(state.entries.find((t) => t.type === 'error').active, true);
});

test('remove deletes an entry and clear empties the drawer', () => {
  let state = initialToastState();
  state = notify(state, { type: 'error', message: 'one' }, 0);
  state = notify(state, { type: 'error', message: 'two' }, 1);
  const id = state.entries[0].id;
  state = toastReducer(state, { type: 'remove', id });
  assert.deepEqual(state.entries.map((t) => t.message), ['two']);
  state = toastReducer(state, { type: 'clear' });
  assert.deepEqual(state.entries, []);
});

test('runtime success clears a grouped failure even without showing a new toast', () => {
  const groupKey = 'runtime_config|node-1';
  let state = initialToastState();
  state = notify(state, {
    type: 'error',
    message: 'Runtime config v1 failed on node-1',
    eventType: 'runtime_config.failed',
    nodeId: 'node-1',
    groupKey,
  }, 1000);
  assert.equal(state.entries.length, 1);
  assert.equal(state.entries[0].active, true);

  state = toastReducer(state, { type: 'clearGroup', groupKey });
  assert.deepEqual(state.entries, []);

  // Another node's failure is not cleared by this node's acknowledgement.
  state = notify(state, {
    type: 'error',
    message: 'Runtime config v1 failed on node-1',
    eventType: 'runtime_config.failed',
    nodeId: 'node-1',
    groupKey,
  }, 2000);
  state = notify(state, {
    type: 'error',
    message: 'Runtime config v1 failed on node-2',
    eventType: 'runtime_config.failed',
    nodeId: 'node-2',
    groupKey: 'runtime_config|node-2',
  }, 2000);
  const same = toastReducer(state, { type: 'clearGroup', groupKey: 'missing' });
  assert.equal(same, state);
  state = toastReducer(state, { type: 'clearGroup', groupKey });
  assert.deepEqual(state.entries.map((t) => t.nodeId), ['node-2']);
});

test('runtime recovery with shared group key replaces the failure toast', () => {
  const groupKey = 'runtime_config|node-1';
  let state = initialToastState();
  state = notify(state, {
    type: 'error',
    message: 'Runtime config v1 failed on node-1',
    eventType: 'runtime_config.failed',
    nodeId: 'node-1',
    groupKey,
  }, 1000);
  state = notify(state, {
    type: 'info',
    message: 'Runtime config v2 applied on node-1',
    eventType: 'runtime_config.applied',
    nodeId: 'node-1',
    groupKey,
  }, 2000);
  assert.equal(state.entries.length, 1);
  assert.equal(state.entries[0].type, 'info');
  assert.equal(state.entries[0].message, 'Runtime config v2 applied on node-1');
  assert.equal(state.entries[0].count, 1);
});
