// A successful status request or config apply can still report an unhealthy scheduler.
export function schedulerHealth({ success, error, forcedEEVDFFallback, lastError }) {
  if (success === false) {
    return { label: 'Error', variant: 'danger', title: error || lastError };
  }
  if (forcedEEVDFFallback === true) {
    return { label: 'EEVDF fallback', variant: 'danger', title: lastError };
  }
  if (lastError) {
    return { label: 'Scheduler error', variant: 'warning', title: lastError };
  }
  return success ? { label: 'OK', variant: 'success' } : { label: 'Unknown', variant: 'secondary' };
}
