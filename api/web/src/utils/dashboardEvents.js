/**
 * Mapping from decoded SSE events to notifications / state changes.
 * Pure so the mapping and suppression rules can be tested with node.
 */

export const RESOURCE_CHANGED_TYPES = [
  'strategies',
  'intents',
  'node-scheduling-policies',
  'node-scheduling-intents',
  'pod-scheduling-metrics',
];

/**
 * Decode a parser event ({ id, event, data: string }) into a normalized
 * envelope. Malformed JSON or non-object payloads return null.
 */
export function parseEventEnvelope(rawEvent) {
  if (!rawEvent || typeof rawEvent.data !== 'string') return null;
  let payload;
  try {
    payload = JSON.parse(rawEvent.data);
  } catch {
    return null;
  }
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return null;
  const data = payload.data && typeof payload.data === 'object' && !Array.isArray(payload.data)
    ? payload.data
    : {};
  return {
    id: rawEvent.id ?? null,
    type: rawEvent.event || 'message',
    time: payload.time || null,
    severity: payload.severity || null,
    nodeId: payload.nodeId || null,
    data,
  };
}

function wasAppliedByThisTab(appliedConfigVersions, configVersion) {
  if (!configVersion) return false;
  if (appliedConfigVersions instanceof Set) return appliedConfigVersions.has(configVersion);
  if (Array.isArray(appliedConfigVersions)) return appliedConfigVersions.includes(configVersion);
  return false;
}

function nodeLabel(nodeId) {
  return nodeId ? ` on ${nodeId}` : '';
}

function makeNotification(type, message, eventType, nodeId, groupKey) {
  return {
    type,
    message,
    eventType,
    nodeId: nodeId || null,
    groupKey: groupKey || `${eventType}|${nodeId || ''}`,
  };
}

export function runtimeConfigOutcomeGroupKey(nodeId) {
  return `runtime_config|${nodeId || ''}`;
}

/**
 * When this tab receives an acknowledgement for its own runtime-config apply,
 * the success toast is suppressed, but any matching failure toast from another
 * tab or an earlier attempt must still be cleared.
 */
export function suppressedRuntimeConfigFailureGroup(decoded, options = {}) {
  if (!decoded || decoded.type !== 'runtime_config.applied') return null;
  const configVersion = decoded.data?.configVersion;
  if (!wasAppliedByThisTab(options.appliedConfigVersions, configVersion)) return null;
  return runtimeConfigOutcomeGroupKey(decoded.nodeId);
}

const RESOURCE_CHANGED_SET = new Set(RESOURCE_CHANGED_TYPES);

/**
 * A reconnect snapshot has no event replay, so every resource page must
 * refetch once even if no resource.changed event arrived while offline.
 */
export function invalidateResourceChanges(previous = {}) {
  const next = { ...(previous || {}) };
  for (const resource of RESOURCE_CHANGED_SET) {
    next[resource] = (next[resource] || 0) + 1;
  }
  return next;
}

/**
 * Map a decoded event to a toast spec, or null when it should stay silent
 * (snapshot, scheduler.status, resource.changed, unknown types, or an apply
 * acknowledgement sent by this tab).
 */
export function notificationForEvent(decoded, options = {}) {
  if (!decoded) return null;
  const { type, data, nodeId } = decoded;
  const label = nodeLabel(nodeId);
  const applied = options.appliedConfigVersions;

  switch (type) {
    case 'scheduler.restarted': {
      const restartCount = data.restartCount;
      const countText = restartCount != null ? ` (${restartCount} restarts)` : '';
      const errorText = data.lastError ? `: ${data.lastError}` : '';
      return makeNotification(
        'warning',
        `Scheduler${label} restarted${countText}${errorText}`,
        type,
        nodeId
      );
    }

    case 'scheduler.unavailable': {
      const errorText = data.lastError ? `: ${data.lastError}` : '';
      return makeNotification(
        'error',
        `Scheduler${label} unavailable${errorText}`,
        type,
        nodeId
      );
    }

    case 'scheduler.fallback': {
      const reasonText = data.reason ? `: ${data.reason}` : '';
      if (data.active) {
        return makeNotification(
          'error',
          `Scheduler${label} entered EEVDF fallback${reasonText}`,
          type,
          nodeId
        );
      }
      return makeNotification(
        'success',
        `Scheduler${label} left EEVDF fallback${reasonText}`,
        type,
        nodeId
      );
    }

    case 'decision_maker.connection': {
      if (data.online) {
        return makeNotification(
          'success',
          `Decision Maker${label} is back online`,
          type,
          nodeId
        );
      }
      const errorText = data.error ? `: ${data.error}` : '';
      return makeNotification(
        'warning',
        `Decision Maker${label} offline${errorText}`,
        type,
        nodeId
      );
    }

    case 'node.readiness': {
      const status = data.status || 'NotReady';
      const nodeName = nodeId || 'unknown';
      if (status === 'Ready') {
        return makeNotification('success', `Node ${nodeName} is Ready`, type, nodeId);
      }
      return makeNotification('warning', `Node ${nodeName} is ${status}`, type, nodeId);
    }

    case 'runtime_config.applied': {
      const configVersion = data.configVersion;
      if (wasAppliedByThisTab(applied, configVersion)) return null;
      const versionText = configVersion ? ` ${configVersion}` : '';
      return makeNotification(
        'info',
        `Runtime config${versionText} applied${label}`,
        type,
        nodeId,
        runtimeConfigOutcomeGroupKey(nodeId)
      );
    }

    case 'runtime_config.failed': {
      const configVersion = data.configVersion;
      const versionText = configVersion ? ` ${configVersion}` : '';
      const errorText = data.error ? `: ${data.error}` : '';
      return makeNotification(
        'error',
        `Runtime config${versionText} failed${label}${errorText}`,
        type,
        nodeId,
        runtimeConfigOutcomeGroupKey(nodeId)
      );
    }

    // Silent state events and unknown event types.
    case 'snapshot':
    case 'scheduler.status':
    case 'resource.changed':
    default:
      return null;
  }
}

/**
 * Merge live scheduler status updates into a scheduler event map.
 * Returns a new map; the caller can then merge it with REST statuses.
 */
export function applySchedulerEventToMap(statuses, decoded) {
  if (!decoded) return statuses;
  const { type, nodeId: envelopeNodeId, data } = decoded;

  if (type === 'scheduler.status') {
    const status = data;
    const id = status?.nodeId || envelopeNodeId;
    if (!id) return statuses;
    const previous = statuses[id] || {};
    return {
      ...statuses,
      [id]: {
        ...previous,
        ...status,
        // Go omits empty fields, so a full status event that clears an error
        // or drift must explicitly overwrite the previous value instead of
        // preserving it.
        lastError: status?.lastError ?? '',
        error: status?.error ?? '',
        restartCount: status?.restartCount ?? 0,
        drift: status?.drift ?? false,
        nodeId: id,
      },
    };
  }

  if (!envelopeNodeId) return statuses;
  const nodeId = envelopeNodeId;
  let patch = null;

  switch (type) {
    case 'scheduler.restarted':
      patch = {
        restartCount: data.restartCount,
        ...(data.lastError !== undefined ? { lastError: data.lastError } : {}),
      };
      break;
    case 'scheduler.unavailable':
      patch = {
        success: false,
        error: data.lastError,
        ...(data.lastError !== undefined ? { lastError: data.lastError } : {}),
      };
      break;
    case 'scheduler.fallback': {
      const previous = statuses[nodeId] || { nodeId };
      const active = !!data.active;
      const next = { ...previous, forcedEEVDFFallback: active };
      if (active) {
        if (data.reason) next.lastError = data.reason;
      } else if (data.reason && previous.lastError === data.reason) {
        next.lastError = null;
      }
      return { ...statuses, [nodeId]: next };
    }
    default:
      return statuses;
  }

  const previous = statuses[nodeId] || { nodeId };
  return { ...statuses, [nodeId]: { ...previous, ...patch } };
}

export function normalizeSchedulerStatus(status) {
  if (!status || typeof status !== 'object') return status;
  return {
    ...status,
    lastError: status.lastError ?? '',
    error: status.error ?? '',
    restartCount: status.restartCount ?? 0,
    drift: status.drift ?? false,
  };
}
