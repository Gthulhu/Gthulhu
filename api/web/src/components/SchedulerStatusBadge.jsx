import React from 'react';
import { AlertCircle, CheckCircle, XCircle } from 'lucide-react';
import { schedulerHealth } from './schedulerHealth.js';

const icons = { success: CheckCircle, danger: XCircle, warning: AlertCircle, secondary: AlertCircle };

export default function SchedulerStatusBadge({ status }) {
  const { label, variant, title } = schedulerHealth(status);
  const Icon = icons[variant];
  return (
    <span className={`badge badge-${variant}`} title={title}>
      <Icon size={12} /> {label}
    </span>
  );
}

export function SchedulerError({ status }) {
  const { variant, title } = schedulerHealth(status);
  if (!title || variant === 'secondary') return null;
  return (
    <div style={{ marginTop: 8, padding: '6px 10px', background: 'var(--color-danger-bg, rgba(239,68,68,0.1))', borderRadius: 6, fontSize: 12, color: 'var(--color-error)', overflowWrap: 'anywhere' }}>
      <strong>Error:</strong> {title}
    </div>
  );
}
