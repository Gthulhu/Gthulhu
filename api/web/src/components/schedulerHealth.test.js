import assert from 'node:assert/strict';
import test from 'node:test';
import { schedulerHealth } from './schedulerHealth.js';

test('a failed request takes priority over previously reported scheduler state', () => {
  assert.deepEqual(schedulerHealth({
    success: false, error: 'offline', forcedEEVDFFallback: true, lastError: 'retrying',
  }), { label: 'Error', variant: 'danger', title: 'offline' });
  assert.equal(schedulerHealth({ success: false }).label, 'Error');
});

test('forced EEVDF fallback takes priority over a restart error', () => {
  assert.deepEqual(schedulerHealth({
    success: true, forcedEEVDFFallback: true, lastError: 'retrying',
  }), { label: 'EEVDF fallback', variant: 'danger', title: 'retrying' });
});

test('an applied config can still report a scheduler error', () => {
  const status = { success: true, forcedEEVDFFallback: false, restartCount: 3, lastError: 'retry in 4s' };
  assert.deepEqual(schedulerHealth(status), {
    label: 'Scheduler error', variant: 'warning', title: status.lastError,
  });
  assert.deepEqual(schedulerHealth({ ...status, lastError: '' }), { label: 'OK', variant: 'success' });
});

test('older nodes without a fallback field make no fallback claim', () => {
  assert.deepEqual(schedulerHealth({ success: true, restartCount: 2 }), { label: 'OK', variant: 'success' });
  assert.equal(schedulerHealth({ success: true, lastError: 'retrying' }).label, 'Scheduler error');
  assert.equal(schedulerHealth({}).label, 'Unknown');
});
