import assert from 'node:assert/strict';
import test from 'node:test';
import {
  isLiveObservationNewer,
  mergeNodeStatus,
  mergeSchedulerStatus,
  mergeSchedulerStatuses,
  schedulerHealth,
} from './schedulerHealth.js';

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

const bootstrap = {
  success: false, configVersion: 'bootstrap', error: 'runtime config not applied yet',
};

test('a healthy daemon running its startup config is neutral', () => {
  assert.deepEqual(schedulerHealth(bootstrap), {
    label: 'Not applied', variant: 'secondary', title: bootstrap.error,
  });
  assert.equal(schedulerHealth({ ...bootstrap, configVersion: 'v1' }).label, 'Error');
});

test('a crash during bootstrap shows the scheduler error', () => {
  assert.deepEqual(schedulerHealth({ ...bootstrap, lastError: 'retrying' }), {
    label: 'Scheduler error', variant: 'warning', title: 'retrying',
  });
});

test('a forced fallback during bootstrap takes priority over a crash', () => {
  assert.deepEqual(schedulerHealth({ ...bootstrap, forcedEEVDFFallback: true }), {
    label: 'EEVDF fallback', variant: 'danger', title: undefined,
  });
  assert.deepEqual(schedulerHealth({ ...bootstrap, forcedEEVDFFallback: true, lastError: 'retrying' }), {
    label: 'EEVDF fallback', variant: 'danger', title: 'retrying',
  });
});

test('live scheduler status overrides REST status and prevents OK for fallback/restart', () => {
  const rest = [
    { nodeId: 'node-1', success: true, forcedEEVDFFallback: false },
    { nodeId: 'node-2', success: true, lastError: null },
  ];
  const live = {
    'node-1': { nodeId: 'node-1', success: true, forcedEEVDFFallback: true, lastError: 'exit 1' },
    'node-2': { nodeId: 'node-2', success: true, lastError: 'retrying' },
  };
  const merged = mergeSchedulerStatuses(rest, live);
  assert.deepEqual(merged.map((s) => s.nodeId), ['node-1', 'node-2']);
  assert.equal(schedulerHealth(merged[0]).label, 'EEVDF fallback');
  assert.equal(schedulerHealth(merged[1]).label, 'Scheduler error');
  assert.deepEqual(mergeSchedulerStatus({ nodeId: 'node-1', success: true }, live['node-1']), {
    nodeId: 'node-1', success: true, forcedEEVDFFallback: true, lastError: 'exit 1',
  });
});

test('merged scheduler statuses preserve REST order and append live-only nodes', () => {
  const rest = [
    { nodeId: 'node-1', success: true },
    { nodeId: 'node-2', success: true },
  ];
  const merged = mergeSchedulerStatuses(rest, {
    'node-2': { nodeId: 'node-2', success: false, error: 'offline' },
    'node-9': { nodeId: 'node-9', success: true, lastError: 'new' },
  });
  assert.deepEqual(merged.map((s) => s.nodeId), ['node-1', 'node-2', 'node-9']);
  assert.equal(merged[1].success, false);
  assert.equal(merged[2].lastError, 'new');
  assert.deepEqual(mergeSchedulerStatuses(rest, {}), rest);
  assert.deepEqual(mergeSchedulerStatuses([], {}), []);
  assert.equal(mergeSchedulerStatus(undefined, undefined), undefined);
  assert.equal(mergeSchedulerStatus(undefined, { nodeId: 'node-9' }).nodeId, 'node-9');
});

test('stale cached live status does not override a newer REST result', () => {
  const restFailure = { nodeId: 'node-1', success: false, error: 'decision maker is offline' };
  const liveOk = { nodeId: 'node-1', success: true, forcedEEVDFFallback: false };

  const stale = mergeSchedulerStatus(restFailure, liveOk, {
    restObservedAt: 10,
    liveObservedAt: 5,
  });
  assert.deepEqual(stale, restFailure);
  assert.equal(schedulerHealth(stale).label, 'Error');

  const equal = mergeSchedulerStatus(restFailure, liveOk, {
    restObservedAt: 10,
    liveObservedAt: 10,
  });
  assert.deepEqual(equal, restFailure);

  const freshLive = mergeSchedulerStatus(restFailure, liveOk, {
    restObservedAt: 10,
    liveObservedAt: 11,
  });
  assert.equal(freshLive.success, true);
  assert.equal(schedulerHealth(freshLive).label, 'OK');

  const restHealthy = { nodeId: 'node-1', success: true };
  const liveFailure = { nodeId: 'node-1', success: false, error: 'offline' };
  assert.deepEqual(
    mergeSchedulerStatus(restHealthy, liveFailure, { restObservedAt: 10, liveObservedAt: 5 }),
    restHealthy
  );
  assert.equal(isLiveObservationNewer(5, 10), false);
  assert.equal(isLiveObservationNewer(11, 10), true);
  assert.equal(isLiveObservationNewer(undefined, 10), true);
});

test('live-only and per-node scheduler overrides respect observation freshness', () => {
  const rest = [
    { nodeId: 'node-1', success: false, error: 'offline' },
    { nodeId: 'node-2', success: true },
  ];
  const live = {
    'node-1': { nodeId: 'node-1', success: true },
    'node-2': { nodeId: 'node-2', success: true, lastError: 'retrying' },
    'node-stale': { nodeId: 'node-stale', success: true },
    'node-fresh': { nodeId: 'node-fresh', success: true, lastError: 'new' },
  };
  const merged = mergeSchedulerStatuses(rest, live, {
    restObservedAt: 10,
    liveObservedAt: {
      'node-1': 5,
      'node-2': 12,
      'node-stale': 5,
      'node-fresh': 12,
    },
  });
  assert.deepEqual(merged.map((s) => s.nodeId), ['node-1', 'node-2', 'node-fresh']);
  assert.equal(merged[0].success, false);
  assert.equal(merged[0].error, 'offline');
  assert.equal(merged[1].lastError, 'retrying');
  assert.equal(merged[2].lastError, 'new');
});

test('node readiness uses the same freshness rule as scheduler status', () => {
  assert.equal(mergeNodeStatus('NotReady', 'Ready', {
    restObservedAt: 10,
    liveObservedAt: 5,
  }), 'NotReady');
  assert.equal(mergeNodeStatus('NotReady', 'Ready', {
    restObservedAt: 10,
    liveObservedAt: 12,
  }), 'Ready');
  assert.equal(mergeNodeStatus('NotReady', 'Ready'), 'Ready');
  assert.equal(mergeNodeStatus('Ready', undefined, {
    restObservedAt: 10,
    liveObservedAt: 5,
  }), 'Ready');
});
