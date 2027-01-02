/**
 * Reconnect backoff for the SSE stream: 1s, 2s, 4s ... capped at 30s, with
 * ±20% jitter. The jittered delay is clamped to [0, max] so the wait never
 * exceeds the 30s cap. Callers reset the attempt counter once a stream opens.
 */
export const RECONNECT_BASE_MS = 1000;
export const RECONNECT_MAX_MS = 30000;
export const RECONNECT_JITTER_RATIO = 0.2;

export function reconnectDelay(attempt, random = Math.random) {
  const safeAttempt = Number.isFinite(attempt) ? Math.max(0, Math.floor(attempt)) : 0;
  const exponential = Math.min(RECONNECT_MAX_MS, RECONNECT_BASE_MS * 2 ** safeAttempt);
  const randomValue = typeof random === 'function' ? random() : Math.random();
  const boundedRandom = Math.min(1, Math.max(0, Number.isFinite(randomValue) ? randomValue : 0.5));
  const jitterFactor = 1 + (boundedRandom * 2 - 1) * RECONNECT_JITTER_RATIO;
  return Math.max(0, Math.min(RECONNECT_MAX_MS, Math.round(exponential * jitterFactor)));
}
