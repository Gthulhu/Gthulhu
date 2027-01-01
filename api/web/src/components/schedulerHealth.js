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

// Merge a REST scheduler status with the latest live SSE status.
export function mergeSchedulerStatus(restStatus, liveStatus) {
  if (!liveStatus) return restStatus;
  if (!restStatus) return liveStatus;
  return { ...restStatus, ...liveStatus };
}

// Merge live stream scheduler statuses (keyed by nodeId) over REST results,
// preserving REST order and appending live-only nodes.
export function mergeSchedulerStatuses(restStatuses = [], liveStatuses = {}) {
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
      merged.push(mergeSchedulerStatus(rest, liveById.get(key)));
      seen.add(key);
    } else {
      merged.push(rest);
    }
  }
  for (const [nodeId, live] of liveById) {
    if (!seen.has(nodeId)) merged.push(live);
  }
  return merged;
}
