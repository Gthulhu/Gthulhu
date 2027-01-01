// A successful status request or config apply can still report an unhealthy scheduler.
export function schedulerHealth({ success, error, configVersion, forcedEEVDFFallback, lastError }) {
  // The Manager reports success: false until it replaces the daemon's startup config.
  const notApplied = success === false && configVersion === 'bootstrap';
  if (success === false && !notApplied) {
    return { label: 'Error', variant: 'danger', title: error || lastError };
  }
  if (forcedEEVDFFallback === true) {
    return { label: 'EEVDF fallback', variant: 'danger', title: lastError };
  }
  if (lastError) {
    return { label: 'Scheduler error', variant: 'warning', title: lastError };
  }
  if (notApplied) {
    return { label: 'Not applied', variant: 'secondary', title: error };
  }
  return success ? { label: 'OK', variant: 'success' } : { label: 'Unknown', variant: 'secondary' };
}

// Live observations are newer only if they arrived after the REST result was
// observed. Missing timestamps keep the previous "live wins" behavior.
export function isLiveObservationNewer(liveObservedAt, restObservedAt) {
  if (liveObservedAt == null || restObservedAt == null) return true;
  return liveObservedAt > restObservedAt;
}

// Merge a REST scheduler status with the latest live SSE status.
export function mergeSchedulerStatus(restStatus, liveStatus, observation = {}) {
  if (!liveStatus) return restStatus;
  const { restObservedAt, liveObservedAt } = observation;
  if (!isLiveObservationNewer(liveObservedAt, restObservedAt)) return restStatus;
  if (!restStatus) return liveStatus;
  return { ...restStatus, ...liveStatus };
}

// Merge node readiness using the same freshness rule as scheduler statuses.
export function mergeNodeStatus(restStatus, liveStatus, observation = {}) {
  if (!liveStatus) return restStatus;
  const { restObservedAt, liveObservedAt } = observation;
  if (!isLiveObservationNewer(liveObservedAt, restObservedAt)) return restStatus;
  return liveStatus;
}

// Merge live stream scheduler statuses (keyed by nodeId) over REST results,
// preserving REST order and appending live-only nodes. Observation timestamps
// prevent stale cached live entries from overriding a newer REST response.
export function mergeSchedulerStatuses(restStatuses = [], liveStatuses = {}, observation = {}) {
  const { restObservedAt, liveObservedAt } = observation;
  const observedAtFor = (nodeId) => (
    liveObservedAt && typeof liveObservedAt === 'object'
      ? liveObservedAt[nodeId]
      : liveObservedAt
  );
  const liveList = Array.isArray(liveStatuses)
    ? liveStatuses
    : Object.values(liveStatuses || {});
  const liveById = new Map();
  for (const status of liveList) {
    if (status?.nodeId) liveById.set(status.nodeId, status);
  }

  const merged = [];
  const seen = new Set();
  for (const rest of restStatuses || []) {
    const key = rest?.nodeId;
    if (key && liveById.has(key)) {
      merged.push(mergeSchedulerStatus(rest, liveById.get(key), {
        restObservedAt,
        liveObservedAt: observedAtFor(key),
      }));
      seen.add(key);
    } else {
      merged.push(rest);
    }
  }
  for (const [nodeId, live] of liveById) {
    if (seen.has(nodeId)) continue;
    const liveAt = observedAtFor(nodeId);
    if (restObservedAt != null && liveAt != null && liveAt <= restObservedAt) {
      continue;
    }
    merged.push(live);
  }
  return merged;
}
