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
