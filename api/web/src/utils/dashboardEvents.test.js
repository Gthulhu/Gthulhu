import assert from 'node:assert/strict';
import test from 'node:test';
import {
  RESOURCE_CHANGED_TYPES,
  applySchedulerEventToMap,
  invalidateResourceChanges,
  notificationForEvent,
  normalizeSchedulerStatus,
  parseEventEnvelope,
  runtimeConfigOutcomeGroupKey,
  suppressedRuntimeConfigFailureGroup,
} from './dashboardEvents.js';

function raw(event, payload, id = 'evt-1') {
  return {
    id,
    event,
    data: JSON.stringify({
      v: 1,
      time: '2026-12-31T01:00:00Z',
      severity: 'info',
      ...payload,
    }),
  };
}

function decode(event, payload, id) {
  return parseEventEnvelope(raw(event, payload, id));
}

test('parses the envelope and rejects invalid JSON', () => {
  const decoded = decode('node.readiness', {
    severity: 'warning',
    nodeId: 'node-3',
    data: { status: 'NotReady' },
  });
  assert.equal(decoded.type, 'node.readiness');
  assert.equal(decoded.nodeId, 'node-3');
  assert.deepEqual(decoded.data, { status: 'NotReady' });
  assert.equal(parseEventEnvelope({ event: 'x', data: '{bad' }), null);
  assert.equal(parseEventEnvelope({ event: 'x', data: 'null' }), null);
});

test('snapshot, scheduler.status, resource.changed and unknown events stay silent', () => {
  assert.equal(notificationForEvent(decode('snapshot', {
    data: { nodes: [], scheduler: [] },
  })), null);
  assert.equal(notificationForEvent(decode('scheduler.status', {
    data: { nodeId: 'node-1', success: true },
  })), null);
  assert.equal(notificationForEvent(decode('resource.changed', {
    data: { resource: 'strategies' },
  })), null);
  assert.equal(notificationForEvent(decode('future.event', {
    data: { anything: true },
  })), null);
  assert.equal(notificationForEvent(null), null);
});

test('maps scheduler events to warning/error/success toasts with lastError', () => {
  const restarted = notificationForEvent(decode('scheduler.restarted', {
    nodeId: 'node-2',
    data: { restartCount: 7, lastError: 'exit status 1' },
  }));
  assert.equal(restarted.type, 'warning');
  assert.match(restarted.message, /node-2/);
  assert.match(restarted.message, /7 restarts/);
  assert.match(restarted.message, /exit status 1/);
  assert.equal(restarted.groupKey, 'scheduler.restarted|node-2');

  const unavailable = notificationForEvent(decode('scheduler.unavailable', {
    nodeId: 'node-2',
    data: { lastError: 'sched_ext unavailable' },
  }));
  assert.equal(unavailable.type, 'error');
  assert.match(unavailable.message, /sched_ext unavailable/);

  const fallbackOn = notificationForEvent(decode('scheduler.fallback', {
    nodeId: 'node-4',
    data: { active: true, reason: 'forced' },
  }));
  assert.equal(fallbackOn.type, 'error');
  assert.match(fallbackOn.message, /EEVDF fallback/);
  assert.match(fallbackOn.message, /forced/);

  const fallbackOff = notificationForEvent(decode('scheduler.fallback', {
    nodeId: 'node-4',
    data: { active: false, reason: 'cleared' },
  }));
  assert.equal(fallbackOff.type, 'success');
  assert.equal(fallbackOff.groupKey, fallbackOn.groupKey);
});

test('maps Decision Maker and node readiness changes', () => {
  const offline = notificationForEvent(decode('decision_maker.connection', {
    data: { online: false, error: 'connection refused' },
  }));
  assert.equal(offline.type, 'warning');
  assert.match(offline.message, /connection refused/);

  const online = notificationForEvent(decode('decision_maker.connection', {
    data: { online: true, error: '' },
  }));
  assert.equal(online.type, 'success');
  assert.equal(online.groupKey, offline.groupKey);

  const offlineWithNode = notificationForEvent(decode('decision_maker.connection', {
    nodeId: 'node-7',
    data: { online: false, error: 'connection refused' },
  }));
  assert.match(offlineWithNode.message, /node-7/);
  assert.equal(offlineWithNode.groupKey, 'decision_maker.connection|node-7');

  const onlineWithNode = notificationForEvent(decode('decision_maker.connection', {
    nodeId: 'node-7',
    data: { online: true, error: '' },
  }));
  assert.match(onlineWithNode.message, /node-7/);
  assert.equal(onlineWithNode.groupKey, offlineWithNode.groupKey);


  const notReady = notificationForEvent(decode('node.readiness', {
    nodeId: 'node-3',
    data: { status: 'NotReady' },
  }));
  assert.equal(notReady.type, 'warning');
  assert.match(notReady.message, /node-3/);
  assert.match(notReady.message, /NotReady/);

  const unknown = notificationForEvent(decode('node.readiness', {
    nodeId: 'node-3',
    data: { status: 'Unknown' },
  }));
  assert.equal(unknown.type, 'warning');

  const ready = notificationForEvent(decode('node.readiness', {
    nodeId: 'node-3',
    data: { status: 'Ready' },
  }));
  assert.equal(ready.type, 'success');
  assert.equal(ready.groupKey, notReady.groupKey);
});

test('this tab suppresses its own runtime_config.applied but not failures', () => {
  const applied = decode('runtime_config.applied', {
    nodeId: 'node-1',
    data: { configVersion: 'v-123' },
  });
  assert.equal(notificationForEvent(applied).type, 'info');
  assert.match(notificationForEvent(applied).message, /v-123/);
  assert.equal(notificationForEvent(applied, {
    appliedConfigVersions: new Set(['v-123']),
  }), null);
  assert.equal(notificationForEvent(applied, {
    appliedConfigVersions: ['other'],
  }).type, 'info');

  const failed = decode('runtime_config.failed', {
    nodeId: 'node-1',
    data: { configVersion: 'v-123', error: 'node offline' },
  });
  const failedToast = notificationForEvent(failed, {
    appliedConfigVersions: new Set(['v-123']),
  });
  assert.equal(failedToast.type, 'error');
  assert.match(failedToast.message, /v-123/);
  assert.match(failedToast.message, /node offline/);

  // Applied and failed outcomes share one group per node so recovery replaces
  // the persistent failure toast instead of leaving both visible.
  assert.equal(failedToast.groupKey, notificationForEvent(applied).groupKey);
  assert.equal(failedToast.groupKey, runtimeConfigOutcomeGroupKey('node-1'));
  const otherNodeApplied = decode('runtime_config.applied', {
    nodeId: 'node-2',
    data: { configVersion: 'v-123' },
  });
  assert.notEqual(notificationForEvent(otherNodeApplied).groupKey, failedToast.groupKey);
});

test('suppressed acknowledgement clears the matching runtime failure group', () => {
  const applied = decode('runtime_config.applied', {
    nodeId: 'node-1',
    data: { configVersion: 'v-123' },
  });
  const failed = decode('runtime_config.failed', {
    nodeId: 'node-1',
    data: { configVersion: 'v-123', error: 'node offline' },
  });
  const options = { appliedConfigVersions: new Set(['v-123']) };
  const failedToast = notificationForEvent(failed, options);
  assert.equal(
    suppressedRuntimeConfigFailureGroup(applied, options),
    failedToast.groupKey
  );
  assert.equal(suppressedRuntimeConfigFailureGroup(applied, {
    appliedConfigVersions: new Set(['other']),
  }), null);
  assert.equal(suppressedRuntimeConfigFailureGroup(failed, options), null);
  assert.equal(suppressedRuntimeConfigFailureGroup(decode('snapshot', {
    data: { nodes: [], scheduler: [] },
  }), options), null);
});

test('a snapshot invalidates every resource counter once', () => {
  const before = { strategies: 3, unknown: 9 };
  const after = invalidateResourceChanges(before);
  for (const resource of RESOURCE_CHANGED_TYPES) {
    const expected = resource === 'strategies' ? 4 : 1;
    assert.equal(after[resource], expected, resource);
  }
  assert.equal(after.unknown, 9);
  assert.equal(before.strategies, 3);
});

test('applies silent scheduler events to the live status map', () => {
  let statuses = {};
  statuses = applySchedulerEventToMap(statuses, decode('scheduler.status', {
    nodeId: 'node-1',
    data: { nodeId: 'node-1', success: true, forcedEEVDFFallback: false },
  }, 's1'));
  assert.equal(statuses['node-1'].success, true);

  statuses = applySchedulerEventToMap(statuses, decode('scheduler.status', {
    data: { nodeId: 'node-7', success: true },
  }, 's1b'));
  assert.equal(statuses['node-7'].success, true);

  statuses = applySchedulerEventToMap(statuses, decode('scheduler.fallback', {
    nodeId: 'node-1',
    data: { active: true, reason: 'fallback reason' },
  }, 's2'));
  assert.equal(statuses['node-1'].forcedEEVDFFallback, true);
  assert.equal(statuses['node-1'].lastError, 'fallback reason');

  statuses = applySchedulerEventToMap(statuses, decode('scheduler.fallback', {
    nodeId: 'node-1',
    data: { active: false, reason: 'fallback reason' },
  }, 's3'));
  assert.equal(statuses['node-1'].forcedEEVDFFallback, false);
  assert.equal(statuses['node-1'].lastError, null);

  statuses = applySchedulerEventToMap(statuses, decode('scheduler.restarted', {
    nodeId: 'node-1',
    data: { restartCount: 9, lastError: 'exit 1' },
  }, 's4'));
  assert.equal(statuses['node-1'].restartCount, 9);
  assert.equal(statuses['node-1'].lastError, 'exit 1');

  statuses = applySchedulerEventToMap(statuses, decode('scheduler.unavailable', {
    nodeId: 'node-2',
    data: { lastError: 'not started' },
  }, 's5'));
  assert.equal(statuses['node-2'].success, false);
  assert.equal(statuses['node-2'].lastError, 'not started');
});

test('a full scheduler.status event clears omitted errors and keeps unknown fallback', () => {
  let statuses = {
    'node-1': {
      nodeId: 'node-1',
      success: true,
      error: 'old error',
      lastError: 'old last error',
      restartCount: 4,
      drift: true,
      forcedEEVDFFallback: true,
    },
  };
  statuses = applySchedulerEventToMap(statuses, decode('scheduler.status', {
    nodeId: 'node-1',
    data: { nodeId: 'node-1', success: true },
  }, 's6'));
  assert.equal(statuses['node-1'].error, '');
  assert.equal(statuses['node-1'].lastError, '');
  assert.equal(statuses['node-1'].restartCount, 0);
  assert.equal(statuses['node-1'].drift, false);
  // The backend omits forcedEEVDFFallback when it is unknown; that must not
  // clear the remembered fallback state.
  assert.equal(statuses['node-1'].forcedEEVDFFallback, true);

  statuses = applySchedulerEventToMap(statuses, decode('scheduler.status', {
    nodeId: 'node-1',
    data: { nodeId: 'node-1', success: true, drift: true },
  }, 's7'));
  assert.equal(statuses['node-1'].drift, true);

  const normalized = normalizeSchedulerStatus({ nodeId: 'n', success: true });
  assert.equal(normalized.lastError, '');
  assert.equal(normalized.drift, false);
  assert.equal(normalizeSchedulerStatus({ nodeId: 'n', success: true, drift: true }).drift, true);
});
