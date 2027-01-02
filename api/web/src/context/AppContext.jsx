import React, { createContext, useContext, useState, useEffect, useCallback, useMemo, useReducer, useRef } from 'react';
import {
  initialToastState,
  selectVisibleToasts,
  toastReducer,
} from '../utils/toastStore.js';
import {
  applySchedulerEventToMap,
  invalidateResourceChanges,
  notificationForEvent,
  normalizeSchedulerStatus,
  parseEventEnvelope,
  suppressedRuntimeConfigFailureGroup,
} from '../utils/dashboardEvents.js';
import { useEventStream } from '../hooks/useEventStream.js';

const AppContext = createContext(null);

export function useApp() {
  const context = useContext(AppContext);
  if (!context) {
    throw new Error('useApp must be used within AppProvider');
  }
  return context;
}

export function AppProvider({ children }) {
  const [jwtToken, setJwtToken] = useState(() => localStorage.getItem('jwtToken'));
  const [refreshToken, setRefreshToken] = useState(() => localStorage.getItem('refreshToken'));
  const [isAuthenticated, setIsAuthenticated] = useState(() => !!localStorage.getItem('jwtToken'));
  const [apiBaseUrl, setApiBaseUrl] = useState(() => localStorage.getItem('apiBaseUrl') || '');
  const [healthHistory, setHealthHistory] = useState([]);
  const [strategyCounter, setStrategyCounter] = useState(0);
  const [currentUser, setCurrentUser] = useState(null);
  const [toastState, dispatchToast] = useReducer(toastReducer, undefined, initialToastState);
  const [liveSnapshot, setLiveSnapshot] = useState(null);
  const [liveSchedulerState, setLiveSchedulerState] = useState({ statuses: {}, observedAt: {} });
  const [liveNodeState, setLiveNodeState] = useState({ statuses: {}, observedAt: {} });
  const [resourceChanges, setResourceChanges] = useState({});
  const refreshRequestRef = useRef(null);
  const appliedConfigVersionsRef = useRef(new Set());
  const liveObservationClockRef = useRef(0);

  const liveSchedulerStatuses = liveSchedulerState.statuses;
  const liveSchedulerObservedAt = liveSchedulerState.observedAt;
  const liveNodes = liveNodeState.statuses;
  const liveNodeObservedAt = liveNodeState.observedAt;

  const nextLiveObservationRevision = useCallback(() => {
    liveObservationClockRef.current += 1;
    return liveObservationClockRef.current;
  }, []);

  const getLiveObservationRevision = useCallback(() => liveObservationClockRef.current, []);

  const toasts = toastState.entries;
  const visibleToasts = useMemo(
    () => selectVisibleToasts(toastState.entries, 3),
    [toastState.entries]
  );

  // API URL helper
  const getApiUrl = useCallback((endpoint) => {
    if (!apiBaseUrl || apiBaseUrl === '') {
      return endpoint;
    }
    const base = apiBaseUrl.replace(/\/$/, '');
    return base + endpoint;
  }, [apiBaseUrl]);

  // Toast notifications
  const showToast = useCallback((type, message, options = {}) => {
    dispatchToast({
      type: 'notify',
      notification: { type, message, ...options },
      now: Date.now(),
      random: Math.random(),
    });
  }, []);

  const removeToast = useCallback((id) => {
    dispatchToast({ type: 'remove', id });
  }, []);

  const clearToasts = useCallback(() => {
    dispatchToast({ type: 'clear' });
  }, []);

  const pauseToast = useCallback((id) => {
    dispatchToast({ type: 'pause', id, now: Date.now() });
  }, []);

  const resumeToast = useCallback((id) => {
    dispatchToast({ type: 'resume', id, now: Date.now() });
  }, []);

  // Single timer for the earliest active toast expiry. Hover/focus pause
  // clears expiresAt, so paused entries are not scheduled here.
  useEffect(() => {
    let nextExpiry = null;
    for (const toast of toastState.entries) {
      if (toast.active && !toast.paused && toast.expiresAt != null) {
        if (nextExpiry == null || toast.expiresAt < nextExpiry) {
          nextExpiry = toast.expiresAt;
        }
      }
    }
    if (nextExpiry == null) return undefined;
    const delay = Math.max(0, nextExpiry - Date.now());
    const timer = setTimeout(() => {
      // +1ms guards against a timer firing just before the boundary.
      dispatchToast({ type: 'expireDue', now: Date.now() + 1 });
    }, delay);
    return () => clearTimeout(timer);
  }, [toastState.entries]);

  // Authentication
  const login = useCallback((tokenOrPayload) => {
    const token = typeof tokenOrPayload === 'string' ? tokenOrPayload : tokenOrPayload?.accessToken;
    const refresh = typeof tokenOrPayload === 'string' ? '' : (tokenOrPayload?.refreshToken || '');
    if (!token) {
      return;
    }
    setJwtToken(token);
    setRefreshToken(refresh || null);
    setIsAuthenticated(true);
    localStorage.setItem('jwtToken', token);
    if (refresh) {
      localStorage.setItem('refreshToken', refresh);
    } else {
      localStorage.removeItem('refreshToken');
    }
  }, []);

  const logout = useCallback(async () => {
    const currentRefreshToken = localStorage.getItem('refreshToken');
    const base = apiBaseUrl ? apiBaseUrl.replace(/\/$/, '') : '';
    if (currentRefreshToken) {
      try {
        await fetch(base + '/api/v1/auth/logout', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ refreshToken: currentRefreshToken })
        });
      } catch {
        // best effort revoke
      }
    }
    setJwtToken(null);
    setRefreshToken(null);
    setIsAuthenticated(false);
    setCurrentUser(null);
    setLiveSnapshot(null);
    setLiveSchedulerState({ statuses: {}, observedAt: {} });
    setLiveNodeState({ statuses: {}, observedAt: {} });
    setResourceChanges({});
    liveObservationClockRef.current = 0;
    appliedConfigVersionsRef.current.clear();
    localStorage.removeItem('jwtToken');
    localStorage.removeItem('refreshToken');
    showToast('info', 'You have been logged out');
  }, [apiBaseUrl, showToast]);

  const clearLocalAuth = useCallback(() => {
    setJwtToken(null);
    setRefreshToken(null);
    setIsAuthenticated(false);
    setCurrentUser(null);
    setLiveSnapshot(null);
    setLiveSchedulerState({ statuses: {}, observedAt: {} });
    setLiveNodeState({ statuses: {}, observedAt: {} });
    setResourceChanges({});
    liveObservationClockRef.current = 0;
    appliedConfigVersionsRef.current.clear();
    localStorage.removeItem('jwtToken');
    localStorage.removeItem('refreshToken');
  }, []);

  const refreshAccessToken = useCallback(async () => {
    if (refreshRequestRef.current) {
      return refreshRequestRef.current;
    }

    const currentRefreshToken = localStorage.getItem('refreshToken') || refreshToken;
    if (!currentRefreshToken) {
      return null;
    }

    refreshRequestRef.current = (async () => {
      const response = await fetch(getApiUrl('/api/v1/auth/refresh'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refreshToken: currentRefreshToken })
      });

      if (!response.ok) {
        return null;
      }
      const data = await response.json();
      if (!data?.success || !data?.data?.accessToken) {
        return null;
      }
      login({ accessToken: data.data.accessToken, refreshToken: data.data.refreshToken || '' });
      return data.data.accessToken;
    })();

    try {
      return await refreshRequestRef.current;
    } finally {
      refreshRequestRef.current = null;
    }
  }, [refreshToken, getApiUrl, login]);

  // Authenticated request helper
  const makeAuthenticatedRequest = useCallback(async (endpoint, options = {}) => {
    if (!isAuthenticated) {
      throw new Error('Authentication required');
    }

    const headers = {
      'Content-Type': 'application/json',
      'Authorization': 'Bearer ' + jwtToken,
      ...options.headers
    };

    try {
      const response = await fetch(getApiUrl(endpoint), {
        ...options,
        headers
      });

      // Handle authentication and authorization errors
      if (response.status === 401) {
        const newAccessToken = await refreshAccessToken();
        if (newAccessToken) {
          const retryResponse = await fetch(getApiUrl(endpoint), {
            ...options,
            headers: {
              'Content-Type': 'application/json',
              'Authorization': 'Bearer ' + newAccessToken,
              ...options.headers
            }
          });
          if (retryResponse.status !== 401) {
            if (retryResponse.status === 403) {
              const retryErrorData = await retryResponse.json().catch(() => ({ error: 'Permission denied' }));
              const retryErrorMsg = retryErrorData.error || 'You do not have permission to perform this action';
              showToast('error', retryErrorMsg);
              throw new Error(retryErrorMsg);
            }
            return retryResponse;
          }
        }

        console.warn('[Auth] 401 Unauthorized - Token expired or revoked, logging out...');
        clearLocalAuth();
        showToast('error', 'Session expired. Please login again.');
        throw new Error('Session expired');
      } else if (response.status === 403) {
        // 403 = Forbidden - Valid token but insufficient permissions -> don't logout
        console.warn('[Auth] 403 Forbidden - Insufficient permissions');
        const errorData = await response.json().catch(() => ({ error: 'Permission denied' }));
        const errorMsg = errorData.error || 'You do not have permission to perform this action';
        showToast('error', errorMsg);
        throw new Error(errorMsg);
      }

      return response;
    } catch (error) {
      // If it's our custom error, just rethrow it
      if (error.message === 'Session expired' || error.message.includes('permission')) {
        throw error;
      }
      
      // For other network errors, log and rethrow
      console.error('[Auth] Request failed:', error);
      throw error;
    }
  }, [isAuthenticated, jwtToken, getApiUrl, refreshAccessToken, clearLocalAuth, showToast]);

  // Runtime config API
  const getRuntimeConfigStatus = useCallback(async (nodeIds = []) => {
    const qs = nodeIds.length ? '?nodeIds=' + nodeIds.join(',') : '';
    const res = await makeAuthenticatedRequest('/api/v1/scheduler/runtime-config/status' + qs);
    const data = await res.json();
    if (!data.success) throw new Error(data.error || 'Failed to get runtime config status');
    return data.data?.results || [];
  }, [makeAuthenticatedRequest]);

  const applyRuntimeConfig = useCallback(async (nodeIds, config) => {
    const configVersion = config?.configVersion;
    if (configVersion) {
      // Record before sending so an SSE event arriving before the HTTP
      // response is still recognised as sent by this tab.
      appliedConfigVersionsRef.current.add(configVersion);
      if (appliedConfigVersionsRef.current.size > 100) {
        const oldest = appliedConfigVersionsRef.current.values().next().value;
        appliedConfigVersionsRef.current.delete(oldest);
      }
    }
    const res = await makeAuthenticatedRequest('/api/v1/scheduler/runtime-config/apply', {
      method: 'POST',
      body: JSON.stringify({ nodeIds, config }),
    });
    const data = await res.json();
    if (!data.success) throw new Error(data.error || 'Failed to apply runtime config');
    return data.data?.results || [];
  }, [makeAuthenticatedRequest]);

  const isConfigVersionAppliedByThisTab = useCallback((configVersion) => (
    !!configVersion && appliedConfigVersionsRef.current.has(configVersion)
  ), []);

  const handleStreamEvent = useCallback((rawEvent) => {
    const decoded = parseEventEnvelope(rawEvent);
    if (!decoded) return;

    if (decoded.type === 'snapshot') {
      const snapshot = decoded.data;
      setLiveSnapshot(snapshot);
      const revision = nextLiveObservationRevision();
      if (Array.isArray(snapshot.scheduler)) {
        const statuses = {};
        const observedAt = {};
        for (const status of snapshot.scheduler) {
          if (status?.nodeId) {
            statuses[status.nodeId] = normalizeSchedulerStatus(status);
            observedAt[status.nodeId] = revision;
          }
        }
        setLiveSchedulerState({ statuses, observedAt });
      } else {
        // The section is omitted when the user lacks scheduler_config.read.
        setLiveSchedulerState({ statuses: {}, observedAt: {} });
      }
      if (Array.isArray(snapshot.nodes)) {
        const statuses = {};
        const observedAt = {};
        for (const node of snapshot.nodes) {
          if (node?.name) {
            statuses[node.name] = node.status;
            observedAt[node.name] = revision;
          }
        }
        setLiveNodeState({ statuses, observedAt });
      } else {
        setLiveNodeState({ statuses: {}, observedAt: {} });
      }
      // There is no event replay while disconnected: a fresh snapshot must
      // silently invalidate every resource page so it refetches once.
      setResourceChanges(prev => invalidateResourceChanges(prev));
      return;
    }

    if (decoded.type === 'node.readiness') {
      if (decoded.nodeId && typeof decoded.data?.status === 'string') {
        const revision = nextLiveObservationRevision();
        setLiveNodeState(prev => ({
          statuses: { ...prev.statuses, [decoded.nodeId]: decoded.data.status },
          observedAt: { ...prev.observedAt, [decoded.nodeId]: revision },
        }));
      }
    }

    if (decoded.type === 'resource.changed') {
      const resource = decoded.data?.resource;
      if (typeof resource === 'string' && resource) {
        setResourceChanges(prev => ({
          ...prev,
          [resource]: (prev[resource] || 0) + 1,
        }));
      }
      return;
    }

    if (
      decoded.type === 'scheduler.status'
      || decoded.type === 'scheduler.restarted'
      || decoded.type === 'scheduler.unavailable'
      || decoded.type === 'scheduler.fallback'
    ) {
      const eventNodeId = decoded.type === 'scheduler.status'
        ? (decoded.data?.nodeId || decoded.nodeId)
        : decoded.nodeId;
      const revision = nextLiveObservationRevision();
      setLiveSchedulerState(prev => {
        const statuses = applySchedulerEventToMap(prev.statuses, decoded);
        if (statuses === prev.statuses) return prev;
        return {
          statuses,
          observedAt: eventNodeId
            ? { ...prev.observedAt, [eventNodeId]: revision }
            : prev.observedAt,
        };
      });
    }

    const notificationOptions = { appliedConfigVersions: appliedConfigVersionsRef.current };
    const notification = notificationForEvent(decoded, notificationOptions);
    if (notification) {
      dispatchToast({
        type: 'notify',
        notification,
        now: Date.now(),
        random: Math.random(),
      });
    } else {
      const clearGroupKey = suppressedRuntimeConfigFailureGroup(decoded, notificationOptions);
      if (clearGroupKey) {
        dispatchToast({ type: 'clearGroup', groupKey: clearGroupKey });
      }
    }
  }, [nextLiveObservationRevision]);

  const liveUpdatesDisconnected = useEventStream({
    enabled: isAuthenticated && !!jwtToken,
    token: jwtToken,
    getApiUrl,
    refreshAccessToken,
    onEvent: handleStreamEvent,
  });

  // Save API config
  const saveApiConfig = useCallback((url) => {
    setApiBaseUrl(url);
    localStorage.setItem('apiBaseUrl', url);
    showToast('success', 'Configuration saved successfully');
  }, [showToast]);

  // Fetch current user profile
  const fetchCurrentUser = useCallback(async () => {
    if (!jwtToken) return;
    try {
      const headers = {
        'Content-Type': 'application/json',
        'Authorization': 'Bearer ' + jwtToken,
      };
      const base = apiBaseUrl ? apiBaseUrl.replace(/\/$/, '') : '';
      const response = await fetch(base + '/api/v1/users/self', { headers });
      if (response.ok) {
        const data = await response.json();
        if (data.success && data.data) {
          setCurrentUser(data.data);
        }
      }
    } catch {
      /* silent – user info is non-critical */
    }
  }, [jwtToken, apiBaseUrl]);

  // Auto-fetch user profile when authenticated
  useEffect(() => {
    if (isAuthenticated && jwtToken) {
      fetchCurrentUser();
    }
  }, [isAuthenticated, jwtToken, fetchCurrentUser]);

  // Handle token from URL (OAuth flows)
  useEffect(() => {
    const urlParams = new URLSearchParams(window.location.search);
    const token = urlParams.get('token');
    if (token) {
      login(token);
      window.history.replaceState({}, document.title, window.location.pathname);
    }
  }, [login]);

  const value = {
    jwtToken,
    isAuthenticated,
    apiBaseUrl,
    healthHistory,
    setHealthHistory,
    strategyCounter,
    setStrategyCounter,
    currentUser,
    setCurrentUser,
    toasts,
    visibleToasts,
    showToast,
    removeToast,
    clearToasts,
    pauseToast,
    resumeToast,
    liveSnapshot,
    liveSchedulerStatuses,
    liveSchedulerObservedAt,
    liveNodes,
    liveNodeObservedAt,
    getLiveObservationRevision,
    resourceChanges,
    liveUpdatesDisconnected,
    isConfigVersionAppliedByThisTab,
    login,
    logout,
    getApiUrl,
    makeAuthenticatedRequest,
    saveApiConfig,
    getRuntimeConfigStatus,
    applyRuntimeConfig
  };

  return (
    <AppContext.Provider value={value}>
      {children}
    </AppContext.Provider>
  );
}
