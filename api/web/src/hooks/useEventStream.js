import { useEffect, useRef, useState } from 'react';
import { SSEParser } from '../utils/sseParser.js';
import { reconnectDelay } from '../utils/reconnectBackoff.js';

export const STREAM_IDLE_TIMEOUT_MS = 45000;

async function cancelBody(response) {
  try {
    if (response?.body && typeof response.body.cancel === 'function') {
      await response.body.cancel();
    }
  } catch {
    // best effort
  }
}

/**
 * Read GET /api/v1/events with fetch() + the custom SSE parser and keep it
 * connected. Auth uses the latest token ref and the shared refreshAccessToken
 * callback (single-flight in AppContext); this hook never clears auth itself.
 * Returns true when the stream is disconnected/reconnecting.
 */
export function useEventStream({
  enabled,
  token,
  getApiUrl,
  refreshAccessToken,
  onEvent,
  idleTimeoutMs = STREAM_IDLE_TIMEOUT_MS,
}) {
  const [disconnected, setDisconnected] = useState(false);

  // Latest-value refs so async stream callbacks never use stale closures.
  const tokenRef = useRef(token);
  const getApiUrlRef = useRef(getApiUrl);
  const refreshRef = useRef(refreshAccessToken);
  const onEventRef = useRef(onEvent);
  const idleTimeoutRef = useRef(idleTimeoutMs);
  tokenRef.current = token;
  getApiUrlRef.current = getApiUrl;
  refreshRef.current = refreshAccessToken;
  onEventRef.current = onEvent;
  idleTimeoutRef.current = idleTimeoutMs;

  useEffect(() => {
    if (!enabled || !token) {
      setDisconnected(false);
      return undefined;
    }

    let disposed = false;
    let reconnectTimer = null;
    let currentController = null;
    let attempt = 0;

    const scheduleReconnect = (delayOverride, markDisconnected = true) => {
      if (disposed || reconnectTimer != null) return;
      if (markDisconnected) {
        setDisconnected((prev) => (prev ? prev : true));
      }
      const delay = delayOverride != null ? delayOverride : reconnectDelay(attempt);
      if (delayOverride == null) attempt += 1;
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null;
        connect();
      }, Math.max(0, delay));
    };

    const connect = async () => {
      if (disposed) return;
      const requestController = new AbortController();
      currentController = requestController;
      let watchdogTimer = null;

      const armWatchdog = () => {
        if (watchdogTimer != null) clearTimeout(watchdogTimer);
        watchdogTimer = setTimeout(() => {
          // Nothing (including heartbeats) received in time: abort and reconnect.
          requestController.abort();
        }, idleTimeoutRef.current);
      };

      try {
        const currentToken = tokenRef.current;
        if (!currentToken) {
          scheduleReconnect();
          return;
        }

        armWatchdog();
        const response = await fetch(getApiUrlRef.current('/api/v1/events'), {
          method: 'GET',
          headers: {
            Authorization: `Bearer ${currentToken}`,
            Accept: 'text/event-stream',
          },
          cache: 'no-store',
          signal: requestController.signal,
        });

        if (disposed) return;

        if (response.status === 401) {
          await cancelBody(response);
          if (disposed) return;
          let refreshedToken = null;
          try {
            refreshedToken = await refreshRef.current?.();
          } catch {
            refreshedToken = null;
          }
          if (disposed) return;
          if (refreshedToken) {
            // login() updates jwtToken state, which aborts/restarts this effect.
            // If the token value happened to stay unchanged, reconnect ourselves.
            tokenRef.current = refreshedToken;
            attempt = 0;
            scheduleReconnect(undefined, false);
          } else {
            // Do not clear auth here; normal requests keep their existing
            // logout behavior and the stream retries with backoff.
            scheduleReconnect();
          }
          return;
        }

        if (!response.ok) {
          await cancelBody(response);
          scheduleReconnect();
          return;
        }

        const contentType = response.headers?.get?.('content-type') || '';
        if (contentType && !contentType.includes('text/event-stream')) {
          await cancelBody(response);
          scheduleReconnect();
          return;
        }
        if (!response.body) {
          scheduleReconnect();
          return;
        }

        // A successful open resets backoff and clears the disconnected badge.
        attempt = 0;
        setDisconnected((prev) => (prev ? false : prev));
        armWatchdog();

        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        const parser = new SSEParser();

        try {
          while (!disposed) {
            const { value, done } = await reader.read();
            if (done) break;
            if (value && value.length > 0) armWatchdog();
            const text = value
              ? decoder.decode(value, { stream: true })
              : '';
            if (text) {
              const events = parser.feed(text);
              for (const event of events) {
                if (disposed) break;
                try {
                  onEventRef.current?.(event);
                } catch (err) {
                  console.error('[Events] Failed to handle event:', err);
                }
              }
            }
          }
          if (disposed) return;

          const tail = decoder.decode();
          if (tail) {
            const events = parser.feed(tail);
            for (const event of events) {
              try {
                onEventRef.current?.(event);
              } catch (err) {
                console.error('[Events] Failed to handle event:', err);
              }
            }
          }
          for (const event of parser.end()) {
            try {
              onEventRef.current?.(event);
            } catch (err) {
              console.error('[Events] Failed to handle event:', err);
            }
          }
        } catch (err) {
          if (disposed) return;
          // Watchdog abort or network failure: reconnect below.
        } finally {
          try {
            reader.cancel().catch(() => {});
          } catch {
            // ignore
          }
        }

        if (!disposed) scheduleReconnect();
      } catch (err) {
        if (disposed) return;
        // Fetch aborted by the watchdog or a network error: reconnect.
        scheduleReconnect();
      } finally {
        if (watchdogTimer != null) clearTimeout(watchdogTimer);
        if (currentController === requestController) currentController = null;
      }
    };

    connect();

    return () => {
      disposed = true;
      if (reconnectTimer != null) {
        clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      if (currentController) {
        try {
          currentController.abort();
        } catch {
          // ignore
        }
        currentController = null;
      }
    };
  }, [enabled, token, getApiUrl]);

  return disconnected;
}
