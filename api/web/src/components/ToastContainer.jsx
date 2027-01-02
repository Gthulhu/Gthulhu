import React, { useEffect, useRef } from 'react';
import { AlertTriangle, CheckCircle, Info, X, XCircle } from 'lucide-react';
import { useApp } from '../context/AppContext';

const iconMap = {
  success: CheckCircle,
  warning: AlertTriangle,
  error: XCircle,
  info: Info,
};

function ToastItem({ toast, onDismiss, onPause, onResume }) {
  const hoverRef = useRef(false);
  const focusRef = useRef(false);
  const pausedRef = useRef(false);

  // If the toast leaves the viewport while hovered/focused, release the pause
  // so its timer can continue (or expire) in the background.
  useEffect(() => () => {
    if (pausedRef.current) {
      pausedRef.current = false;
      onResume(toast.id);
    }
  }, [onResume, toast.id]);

  const syncPause = () => {
    const shouldPause = hoverRef.current || focusRef.current;
    if (shouldPause && !pausedRef.current) {
      pausedRef.current = true;
      onPause(toast.id);
    } else if (!shouldPause && pausedRef.current) {
      pausedRef.current = false;
      onResume(toast.id);
    }
  };

  const Icon = iconMap[toast.type] || Info;
  const role = toast.type === 'error' ? 'alert' : 'status';

  return (
    <div
      className={`toast toast-${toast.type}`}
      role={role}
      onMouseEnter={() => {
        hoverRef.current = true;
        syncPause();
      }}
      onMouseLeave={() => {
        hoverRef.current = false;
        syncPause();
      }}
      onFocus={() => {
        focusRef.current = true;
        syncPause();
      }}
      onBlur={(event) => {
        if (event.currentTarget.contains(event.relatedTarget)) return;
        focusRef.current = false;
        syncPause();
      }}
    >
      <span className="toast-icon" aria-hidden="true">
        <Icon size={16} />
      </span>
      <div className="toast-body">
        <div className="toast-message">{toast.message}</div>
        {toast.count > 1 && (
          <span className="toast-count" aria-label={`${toast.count} occurrences`}>
            ×{toast.count}
          </span>
        )}
      </div>
      <button
        type="button"
        className="toast-dismiss"
        aria-label="Dismiss notification"
        title="Dismiss notification"
        onClick={() => onDismiss(toast.id)}
      >
        <X size={14} />
      </button>
    </div>
  );
}

export default function ToastContainer() {
  const { visibleToasts, removeToast, pauseToast, resumeToast } = useApp();

  if (!visibleToasts.length) return null;

  return (
    <div className="toast-viewport" aria-label="Notifications">
      {visibleToasts.map((toast) => (
        <ToastItem
          key={toast.id}
          toast={toast}
          onDismiss={removeToast}
          onPause={pauseToast}
          onResume={resumeToast}
        />
      ))}
    </div>
  );
}
