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
