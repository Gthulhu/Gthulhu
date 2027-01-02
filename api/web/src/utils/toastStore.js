/**
 * Pure toast/notification store.
 *
 * - Entries stay in the drawer history (latest 50), including after an
 *   auto-close; manual dismissal removes the entry completely.
 * - At most 3 active entries are shown in the corner viewport; the rest are
 *   visible only in the drawer.
 * - Repeated notifications with the same group key (event type + node) update
 *   the existing entry, increment its counter and refresh timestamp/timer.
 * - A recovery notification (same group key, different severity) replaces the
 *   matching problem entry and resets its counter.
 */
export const MAX_TOAST_ENTRIES = 50;
export const MAX_VISIBLE_TOASTS = 3;

export const TOAST_DURATION_MS = {
  info: 5000,
  success: 5000,
  warning: 10000,
  error: null,
};

const VALID_TYPES = new Set(['info', 'success', 'warning', 'error']);

export function initialToastState() {
  return { entries: [], nextSeq: 1 };
}

export function toastDurationMs(type) {
  return Object.prototype.hasOwnProperty.call(TOAST_DURATION_MS, type)
    ? TOAST_DURATION_MS[type]
    : TOAST_DURATION_MS.info;
}

function normalizeType(type) {
  return VALID_TYPES.has(type) ? type : 'info';
}

function groupKeyFor(notification) {
  if (notification.groupKey) return notification.groupKey;
  if (notification.eventType) {
    return `${notification.eventType}|${notification.nodeId || ''}`;
  }
  return null;
}

function makeToastId(seq, random) {
  const randomValue = typeof random === 'number' ? random : Math.random();
  const bounded = Number.isFinite(randomValue)
    ? Math.min(1, Math.max(0, randomValue))
    : Math.random();
  const suffix = Math.floor(bounded * 0xffffffff).toString(36);
  return `toast-${seq}-${suffix || '0'}`;
}

function buildNotification(notification, now) {
  const type = normalizeType(notification?.type);
  const duration = toastDurationMs(type);
  const nodeId = notification?.nodeId || null;
  const eventType = notification?.eventType || null;
  const groupKey = groupKeyFor({ ...notification, nodeId, eventType });
  return {
    type,
    message: String(notification?.message ?? ''),
    timestamp: new Date(now).toISOString(),
    createdAt: now,
    updatedAt: now,
    count: 1,
    eventType,
    nodeId,
    groupKey,
    active: true,
    paused: false,
    expiresAt: duration == null ? null : now + duration,
    remainingMs: duration,
  };
}

export function toastReducer(state, action) {
  switch (action?.type) {
    case 'notify': {
      const now = action.now ?? Date.now();
      const notification = buildNotification(action.notification || {}, now);
      const existingIndex = notification.groupKey
        ? state.entries.findIndex((entry) => entry.groupKey === notification.groupKey)
        : -1;

      if (existingIndex === -1) {
        const toast = {
          ...notification,
          id: makeToastId(state.nextSeq, action.random),
        };
        let entries = [...state.entries, toast];
        if (entries.length > MAX_TOAST_ENTRIES) {
          entries = entries.slice(entries.length - MAX_TOAST_ENTRIES);
        }
        return { entries, nextSeq: state.nextSeq + 1 };
      }

      const existing = state.entries[existingIndex];
      const keepPaused = existing.active && existing.paused;
      const pausedFields = keepPaused ? { paused: true, expiresAt: null } : null;
      let updated;
      if (existing.type === notification.type) {
        // Repeat for the same event state: update existing toast, count++.
        updated = {
          ...existing,
          ...notification,
          ...(pausedFields || {}),
          id: existing.id,
          createdAt: existing.createdAt,
          count: (existing.count || 1) + 1,
        };
      } else {
        // Recovery/problem state transition: replace matching entry in place.
        updated = {
          ...notification,
          ...(pausedFields || {}),
          id: existing.id,
          createdAt: existing.createdAt,
          count: 1,
        };
      }

      const entries = [...state.entries];
      entries.splice(existingIndex, 1);
      entries.push(updated);
      if (entries.length > MAX_TOAST_ENTRIES) {
        entries.splice(0, entries.length - MAX_TOAST_ENTRIES);
      }
      return { entries, nextSeq: state.nextSeq };
    }

    case 'expireDue': {
      const now = action.now ?? Date.now();
      let changed = false;
      const entries = state.entries.map((toast) => {
        if (toast.active && !toast.paused && toast.expiresAt != null && toast.expiresAt <= now) {
          changed = true;
          return { ...toast, active: false, expiresAt: null, remainingMs: 0 };
        }
        return toast;
      });
      return changed ? { ...state, entries } : state;
    }

    case 'pause': {
      const now = action.now ?? Date.now();
      let changed = false;
      const entries = state.entries.map((toast) => {
        if (toast.id !== action.id || !toast.active || toast.paused) {
          return toast;
        }
        changed = true;
        return {
          ...toast,
          remainingMs: toast.expiresAt == null ? null : Math.max(0, toast.expiresAt - now),
          expiresAt: null,
          paused: true,
        };
      });
      return changed ? { ...state, entries } : state;
    }

    case 'resume': {
      const now = action.now ?? Date.now();
      let changed = false;
      const entries = state.entries.map((toast) => {
        if (toast.id !== action.id || !toast.active || !toast.paused) return toast;
        changed = true;
        return {
          ...toast,
          expiresAt: toast.remainingMs == null ? null : now + toast.remainingMs,
          paused: false,
        };
      });
      return changed ? { ...state, entries } : state;
    }

    case 'remove': {
      const entries = state.entries.filter((toast) => toast.id !== action.id);
      return entries.length === state.entries.length ? state : { ...state, entries };
    }

    case 'clearGroup': {
      if (!action.groupKey) return state;
      const entries = state.entries.filter((toast) => toast.groupKey !== action.groupKey);
      return entries.length === state.entries.length ? state : { ...state, entries };
    }

    case 'clear':
      return state.entries.length === 0 ? state : { ...state, entries: [] };

    default:
      return state;
  }
}

/**
 * Active toasts shown in the corner viewport, newest first, capped at `max`.
 * Entries beyond the cap remain in the drawer only.
 */
export function selectVisibleToasts(entries, max = MAX_VISIBLE_TOASTS) {
  return entries
    .filter((toast) => toast.active)
    .sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0) || (b.createdAt || 0) - (a.createdAt || 0))
    .slice(0, max);
}
