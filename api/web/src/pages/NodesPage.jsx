import React, { useState, useEffect, useCallback, useMemo, useRef } from 'react';
import { useNavigate } from 'react-router-dom';
import { useApp } from '../context/AppContext';
import SchedulerStatusBadge, { SchedulerError } from '../components/SchedulerStatusBadge';
import { mergeNodeStatus, mergeSchedulerStatuses } from '../components/schedulerHealth.js';
import {
  Server,
  RefreshCw,
  CheckCircle,
  XCircle,
  Loader2,
  Cpu,
  Save,
  AlertCircle,
  ChevronDown,
  ChevronRight,
  Eye,
  ExternalLink,
} from 'lucide-react';

const SCX_SCHEDULERS = [
  'scx_bpfland',
  'scx_cake',
  'scx_lavd',
  'scx_layered',
  'scx_rustland',
  'scx_rusty',
  'scx_tickless',
  'scx_timely',
  'scx_wd40',
];

export default function NodesPage() {
  const {
    isAuthenticated,
    makeAuthenticatedRequest,
    getApiUrl,
    showToast,
    healthHistory,
    setHealthHistory,
    applyRuntimeConfig,
    getRuntimeConfigStatus,
    liveSchedulerStatuses,
    liveSchedulerObservedAt,
    liveNodes,
    liveNodeObservedAt,
    getLiveObservationRevision,
  } = useApp();
  const navigate = useNavigate();

  // Nodes
  const [nodes, setNodes] = useState([]);
  const [nodesObservedAt, setNodesObservedAt] = useState(0);
  const [loadingNodes, setLoadingNodes] = useState(false);

  // Health
  const [healthStatus, setHealthStatus] = useState(null); // null | 'healthy' | 'unhealthy'
  const [healthData, setHealthData] = useState(null);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const intervalRef = useRef(null);

  // Runtime config state
  const [runtimeConfig, setRuntimeConfig] = useState({
    schedulerEnabled: true,
    monitoringEnabled: true,
    mode: 'gthulhu',
    schedulerName: 'scx_bpfland',
    sliceNsDefault: 20000000,
    sliceNsMin: 1000000,
    kernelMode: true,
    maxTimeWatchdog: true,
    earlyProcessing: false,
    builtinIdle: false,
  });
  const [nodeStatuses, setNodeStatuses] = useState([]);
  const [nodeStatusesObservedAt, setNodeStatusesObservedAt] = useState(0);
  const [applying, setApplying] = useState(false);
  const [loadingStatus, setLoadingStatus] = useState(false);
  const [expandedConfigNodes, setExpandedConfigNodes] = useState(new Set());

  const fetchNodes = useCallback(async () => {
    if (!isAuthenticated) return;
    setLoadingNodes(true);
    try {
      const response = await makeAuthenticatedRequest('/api/v1/nodes');
      const data = await response.json();
      const observedAt = getLiveObservationRevision();
      if (data.success && data.data?.nodes) {
        setNodes(data.data.nodes);
      } else {
        setNodes([]);
      }
      setNodesObservedAt(observedAt);
    } catch (err) {
      showToast('error', 'Failed to fetch nodes: ' + err.message);
      setNodes([]);
      setNodesObservedAt(getLiveObservationRevision());
    } finally {
      setLoadingNodes(false);
    }
  }, [isAuthenticated, makeAuthenticatedRequest, showToast, getLiveObservationRevision]);

  const checkHealth = useCallback(async () => {
    try {
      const response = await fetch(getApiUrl('/health'));
      const data = await response.json();
      const isHealthy = response.ok && data.status === 'healthy';

      setHealthStatus(isHealthy ? 'healthy' : 'unhealthy');
      setHealthData(data);

      setHealthHistory((prev) => {
        const updated = [...prev, { timestamp: new Date().toISOString(), healthy: isHealthy, data }];
        if (updated.length > 10) updated.shift();
        return updated;
      });
    } catch (err) {
      setHealthStatus('unhealthy');
      setHealthData({ error: err.message });

      setHealthHistory((prev) => {
        const updated = [...prev, { timestamp: new Date().toISOString(), healthy: false, error: err.message }];
        if (updated.length > 10) updated.shift();
        return updated;
      });
    }
  }, [getApiUrl, setHealthHistory]);

  const fetchNodeStatuses = useCallback(async () => {
    if (!isAuthenticated) return;
    setLoadingStatus(true);
    try {
      const results = await getRuntimeConfigStatus();
      const observedAt = getLiveObservationRevision();
      setNodeStatuses(results);
      setNodeStatusesObservedAt(observedAt);
    } catch (err) {
      showToast('error', err.message);
    } finally {
      setLoadingStatus(false);
    }
  }, [isAuthenticated, getRuntimeConfigStatus, showToast, getLiveObservationRevision]);

  const handleApplyRuntimeConfig = async () => {
    setApplying(true);
    try {
      const configVersion = new Date().toISOString();
      const config = {
        ...runtimeConfig,
        configVersion,
        schedulerEnabled: runtimeConfig.mode !== 'none',
        schedulerName: runtimeConfig.mode === 'scx' ? runtimeConfig.schedulerName : '',
      };
      const results = await applyRuntimeConfig([], config);
      if (!results.length) {
        showToast('error', 'No nodes reported an apply result');
        return;
      }
      // An apply acknowledgement has no scheduler health. Retain individual
      // failures and show Unknown for successful nodes until status arrives.
      const pending = results.map(result => result.success
        ? { nodeId: result.nodeId, host: result.host }
        : result);
      setNodeStatuses(pending);
      setNodeStatusesObservedAt(getLiveObservationRevision());
      if (results.some(result => result.success)) {
        const statuses = await getRuntimeConfigStatus();
        const observedAt = getLiveObservationRevision();
        const byNode = new Map(statuses.map(status => [status.nodeId, status]));
        for (const node of pending) {
          if (node.success === false || !byNode.has(node.nodeId)) byNode.set(node.nodeId, node);
        }
        setNodeStatuses([...byNode.values()]);
        setNodeStatusesObservedAt(observedAt);
      }
      if (results.some(result => !result.success)) {
        showToast('error', 'Runtime config failed on one or more nodes');
      } else {
        showToast('success', 'Runtime config applied successfully');
      }
    } catch (err) {
      showToast('error', err.message);
    } finally {
      setApplying(false);
    }
  };

  useEffect(() => {
    if (isAuthenticated) {
      fetchNodes();
      fetchNodeStatuses();
    }
  }, [isAuthenticated, fetchNodes, fetchNodeStatuses]);

  useEffect(() => {
    checkHealth();
  }, [checkHealth]);

  useEffect(() => {
    if (autoRefresh) {
      intervalRef.current = setInterval(checkHealth, 5000);
    } else {
      if (intervalRef.current) clearInterval(intervalRef.current);
    }
    return () => {
      if (intervalRef.current) clearInterval(intervalRef.current);
    };
  }, [autoRefresh, checkHealth]);

  const healthyCount = healthHistory.filter((h) => h.healthy).length;
  const totalChecks = healthHistory.length;
  const mergedNodeStatuses = useMemo(
    () => mergeSchedulerStatuses(nodeStatuses, liveSchedulerStatuses, {
      restObservedAt: nodeStatusesObservedAt,
      liveObservedAt: liveSchedulerObservedAt,
    }),
    [nodeStatuses, liveSchedulerStatuses, nodeStatusesObservedAt, liveSchedulerObservedAt]
  );
  const nodeStatus = (node) => mergeNodeStatus(node.status, liveNodes[node.name], {
    restObservedAt: nodesObservedAt,
    liveObservedAt: liveNodeObservedAt?.[node.name],
  });

  return (
    <div>
      {/* Page header */}
      <div className="page-header">
        <div>
          <h1 className="page-title">Nodes & Health</h1>
          <p className="page-subtitle">Cluster node overview and system health monitoring</p>
        </div>
        <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          <label className="toggle-switch-label" style={{ fontSize: 13, color: 'var(--color-text-secondary)' }}>
            <input
              type="checkbox"
              checked={autoRefresh}
              onChange={() => setAutoRefresh((v) => !v)}
            />
            <span style={{ marginLeft: 6 }}>Auto-refresh</span>
          </label>
          <button className="btn btn-secondary btn-sm" onClick={() => { fetchNodes(); checkHealth(); }}>
            <RefreshCw size={14} />
            <span>Refresh</span>
          </button>
        </div>
      </div>

      {/* Stat cards */}
      <div className="stat-cards">
        <div className="stat-card">
          <div className="stat-card-label">Total Nodes</div>
          <div className="stat-card-value">{loadingNodes ? '--' : nodes.length}</div>
        </div>
        <div className="stat-card">
          <div className="stat-card-label">Ready Nodes</div>
          <div className="stat-card-value">
            {loadingNodes ? '--' : nodes.filter((n) => nodeStatus(n) === 'Ready').length}
          </div>
        </div>
        <div className="stat-card">
          <div className="stat-card-label">API Health</div>
          <div className="stat-card-value" style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
            {healthStatus === null ? (
              '--'
            ) : healthStatus === 'healthy' ? (
              <>
                <span className="health-dot healthy" />
                OK
              </>
            ) : (
              <>
                <span className="health-dot unhealthy" />
                FAIL
              </>
            )}
          </div>
        </div>
        <div className="stat-card">
          <div className="stat-card-label">Uptime</div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: 4 }}>
            <div style={{ display: 'flex', gap: 3, alignItems: 'center' }}>
              {Array.from({ length: 10 }).map((_, i) => {
                const entry = healthHistory[i];
                const color = !entry
                  ? 'var(--color-border)'
                  : entry.healthy
                    ? 'var(--color-success, #22c55e)'
                    : 'var(--color-danger, #ef4444)';
                return (
                  <div
                    key={i}
                    title={entry ? `${new Date(entry.timestamp).toLocaleTimeString()} — ${entry.healthy ? 'Healthy' : 'Failed'}` : 'No data'}
                    style={{
                      width: 6,
                      height: 20,
                      borderRadius: 2,
                      background: color,
                      transition: 'background 0.3s',
                    }}
                  />
                );
              })}
            </div>
            <span style={{ fontSize: 13, fontWeight: 600, color: 'var(--color-text-primary)' }}>
              {totalChecks === 0 ? '--' : `${Math.round((healthyCount / totalChecks) * 100)}%`}
            </span>
          </div>
        </div>
      </div>

      {/* Nodes table */}
      <div className="card">
        <div className="card-header">
          <h3 className="card-title">
            <Server size={16} />
            Cluster Nodes
          </h3>
        </div>
        <div className="card-body" style={{ padding: 0 }}>
          {loadingNodes ? (
            <div className="empty-state">
              <Loader2 size={20} className="spin" />
              <p>Loading nodes...</p>
            </div>
          ) : nodes.length === 0 ? (
            <div className="empty-state">
              <Server size={20} />
              <p>No nodes found</p>
            </div>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th>NODE NAME</th>
                  <th>STATUS</th>
                  <th>ACTIONS</th>
                </tr>
              </thead>
              <tbody>
                {nodes.map((node) => {
                  const status = nodeStatus(node);
                  return (
                    <tr key={node.name}>
                      <td style={{ fontWeight: 500 }}>{node.name}</td>
                      <td>
                        <span className={`badge ${status === 'Ready' ? 'badge-success' : 'badge-warning'}`}>
                          {status === 'Ready' ? <CheckCircle size={12} /> : <XCircle size={12} />}
                          {status}
                        </span>
                      </td>
                      <td>
                        <button
                          className="btn btn-ghost btn-sm"
                          onClick={() => navigate(`/nodes/${encodeURIComponent(node.name)}`)}
                        >
                          <Eye size={14} />
                          View Details
                        </button>
                        <button
                          className="btn btn-ghost btn-sm"
                          onClick={() => navigate(`/nodes/${encodeURIComponent(node.name)}?edit=1`)}
                          style={{ marginLeft: 4 }}
                        >
                          <Cpu size={14} />
                          Edit Config
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      </div>

      {/* Scheduler Runtime Config */}
      <div className="card" style={{ minWidth: 240 }}>
        <div className="card-header" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <h3 className="card-title">
            <Cpu size={16} />
            Scheduler Runtime Config
          </h3>
          <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
            <a
              href="https://wiki.cachyos.org/configuration/sched-ext/"
              target="_blank"
              rel="noopener noreferrer"
              className="btn btn-ghost btn-sm"
              title="Learn more about scx schedulers"
              style={{ display: 'flex', alignItems: 'center', gap: 4 }}
            >
              <ExternalLink size={14} />
              <span>About scx schedulers</span>
            </a>
            <button
              className="btn btn-sm"
              onClick={fetchNodeStatuses}
              disabled={loadingStatus}
              style={{ display: 'flex', alignItems: 'center', gap: 4 }}
              title="Refresh node statuses"
            >
              <RefreshCw size={14} style={{ animation: loadingStatus ? 'spin 1s linear infinite' : 'none' }} />
            </button>
          </div>
        </div>
        <div className="card-body" style={{ padding: 'var(--space-xl)' }}>
          {/* Toggle row */}
          <div style={{ display: 'flex', gap: 24, marginBottom: 20, flexWrap: 'wrap' }}>
            {[
              { key: 'schedulerEnabled', label: 'Scheduler Enabled' },
              { key: 'monitoringEnabled', label: 'Monitoring Enabled' },
              { key: 'kernelMode', label: 'Kernel Mode' },
              { key: 'maxTimeWatchdog', label: 'Max-Time Watchdog' },
              { key: 'earlyProcessing', label: 'Early Processing' },
              { key: 'builtinIdle', label: 'Built-in Idle' },
            ].map(({ key, label }) => (
              <label key={key} style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: 'pointer', userSelect: 'none' }}>
                <input
                  type="checkbox"
                  checked={runtimeConfig[key]}
                  onChange={(e) => setRuntimeConfig(prev => ({ ...prev, [key]: e.target.checked }))}
                />
                <span style={{ fontSize: 13 }}>{label}</span>
              </label>
            ))}
          </div>

          {/* Form fields */}
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(200px, 1fr))', gap: 16, marginBottom: 20 }}>
            <div className="form-group" style={{ marginBottom: 0 }}>
              <label className="form-label">Mode</label>
              <select
                className="form-input"
                value={runtimeConfig.mode}
                onChange={(e) => setRuntimeConfig(prev => ({ ...prev, mode: e.target.value, schedulerEnabled: e.target.value !== 'none' }))}
              >
                <option value="none">none</option>
                <option value="gthulhu">gthulhu</option>
                <option value="simple">simple</option>
                <option value="scx">scx</option>
              </select>
            </div>
            {runtimeConfig.mode === 'scx' && (
              <div className="form-group" style={{ marginBottom: 0 }}>
                <label className="form-label">SCX Scheduler</label>
                <select
                  className="form-input"
                  value={runtimeConfig.schedulerName}
                  onChange={(e) => setRuntimeConfig(prev => ({ ...prev, schedulerName: e.target.value }))}
                >
                  {SCX_SCHEDULERS.map(name => (
                    <option key={name} value={name}>{name}</option>
                  ))}
                </select>
              </div>
            )}
            <div className="form-group" style={{ marginBottom: 0 }}>
              <label className="form-label">Default Slice (ns)</label>
              <input
                type="number"
                className="form-input"
                step={1000000}
                min={1000000}
                value={runtimeConfig.sliceNsDefault}
                onChange={(e) => setRuntimeConfig(prev => ({ ...prev, sliceNsDefault: Number(e.target.value) }))}
              />
            </div>
            <div className="form-group" style={{ marginBottom: 0 }}>
              <label className="form-label">Min Slice (ns)</label>
              <input
                type="number"
                className="form-input"
                step={100000}
                min={100000}
                value={runtimeConfig.sliceNsMin}
                onChange={(e) => setRuntimeConfig(prev => ({ ...prev, sliceNsMin: Number(e.target.value) }))}
              />
            </div>
          </div>

          <div style={{ marginBottom: 24 }}>
            <button
              className="btn btn-primary btn-sm"
              onClick={handleApplyRuntimeConfig}
              disabled={applying}
            >
              <Save size={14} />
              <span>{applying ? 'Applying…' : 'Apply to All Nodes'}</span>
            </button>
          </div>

          {/* Per-node status list (expandable) */}
          <h4 style={{ fontSize: 13, fontWeight: 600, color: 'var(--color-text-secondary)', marginBottom: 12 }}>Node Config Status</h4>
          {mergedNodeStatuses.length > 0 ? (
            <div style={{ border: '1px solid var(--color-border)', borderRadius: 8, overflow: 'hidden' }}>
              {mergedNodeStatuses.map((n, i) => {
                const isExpanded = expandedConfigNodes.has(n.nodeId);
                const toggleExpand = () => {
                  setExpandedConfigNodes(prev => {
                    const next = new Set(prev);
                    next.has(n.nodeId) ? next.delete(n.nodeId) : next.add(n.nodeId);
                    return next;
                  });
                };
                return (
                  <div key={n.nodeId || n.host || i} style={{ borderBottom: i < mergedNodeStatuses.length - 1 ? '1px solid var(--color-border)' : 'none' }}>
                    {/* Summary row */}
                    <div
                      onClick={toggleExpand}
                      style={{
                        padding: '10px 14px',
                        display: 'flex',
                        flexWrap: 'wrap',
                        gap: 8,
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        cursor: 'pointer',
                        transition: 'background 0.15s',
                        fontSize: 13,
                      }}
                      onMouseEnter={(e) => (e.currentTarget.style.background = 'var(--color-page-bg)')}
                      onMouseLeave={(e) => (e.currentTarget.style.background = 'transparent')}
                    >
                      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, minWidth: 0 }}>
                        {isExpanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                        <span style={{ fontFamily: 'monospace', fontSize: 12, fontWeight: 500 }}>{n.nodeId}</span>
                        {n.host && <span style={{ color: 'var(--color-text-secondary)', fontSize: 12 }}>({n.host})</span>}
                      </div>
                      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 12 }}>
                        {n.configVersion && (
                          <span style={{ fontSize: 11, color: 'var(--color-text-secondary)', fontFamily: 'monospace' }}>v{n.configVersion}</span>
                        )}
                        {n.drift && (
                          <span className="badge badge-warning" style={{ display: 'flex', alignItems: 'center', gap: 4, fontSize: 11 }}>
                            <AlertCircle size={12} /> Drift
                          </span>
                        )}
                        <SchedulerStatusBadge status={n} />
                      </div>
                    </div>
                    {/* Expanded config detail */}
                    {isExpanded && (
                      <div style={{ padding: '0 14px 14px 36px', fontSize: 13 }}>
                        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(200px, 1fr))', gap: 10, marginBottom: 10 }}>
                          {n.config ? (
                            <>
                              <div className="detail-item">
                                <span className="detail-label">Mode</span>
                                <span className="detail-value">{n.config.mode || '—'}</span>
                              </div>
                              {n.config.schedulerName && (
                                <div className="detail-item">
                                  <span className="detail-label">Scheduler</span>
                                  <span className="detail-value">{n.config.schedulerName}</span>
                                </div>
                              )}
                              <div className="detail-item">
                                <span className="detail-label">Scheduler Enabled</span>
                                <span className="detail-value">{n.config.schedulerEnabled ? 'Yes' : 'No'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Monitoring Enabled</span>
                                <span className="detail-value">{n.config.monitoringEnabled ? 'Yes' : 'No'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Default Slice (ns)</span>
                                <span className="detail-value" style={{ fontFamily: 'monospace' }}>{n.config.sliceNsDefault?.toLocaleString() || '—'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Min Slice (ns)</span>
                                <span className="detail-value" style={{ fontFamily: 'monospace' }}>{n.config.sliceNsMin?.toLocaleString() || '—'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Kernel Mode</span>
                                <span className="detail-value">{n.config.kernelMode ? 'Yes' : 'No'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Max-Time Watchdog</span>
                                <span className="detail-value">{n.config.maxTimeWatchdog ? 'Yes' : 'No'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Early Processing</span>
                                <span className="detail-value">{n.config.earlyProcessing ? 'Yes' : 'No'}</span>
                              </div>
                              <div className="detail-item">
                                <span className="detail-label">Built-in Idle</span>
                                <span className="detail-value">{n.config.builtinIdle ? 'Yes' : 'No'}</span>
                              </div>
                            </>
                          ) : (
                            <p style={{ color: 'var(--color-text-secondary)', gridColumn: '1 / -1' }}>
                              No config has been applied to this node yet. Use the form above to apply a config.
                            </p>
                          )}
                        </div>
                        <div style={{ display: 'flex', gap: 20, fontSize: 12, color: 'var(--color-text-secondary)', flexWrap: 'wrap' }}>
                          {n.appliedAt && <span>Applied: {new Date(n.appliedAt).toLocaleString()}</span>}
                          {n.restartCount != null && <span>Restarts: {n.restartCount}</span>}
                        </div>
                        {n.desiredConfig && (
                          <div style={{ marginTop: 8, fontSize: 12, color: 'var(--color-text-secondary)' }}>
                            Desired: {n.desiredConfig.mode || '—'}{n.desiredConfig.schedulerName ? ` / ${n.desiredConfig.schedulerName}` : ''}
                          </div>
                        )}
                        <SchedulerError status={n} />
                        <div style={{ marginTop: 10, display: 'flex', gap: 8 }}>
                          <button
                            className="btn btn-ghost btn-sm"
                            onClick={() => navigate(`/nodes/${encodeURIComponent(n.nodeId)}`)}
                          >
                            <Eye size={14} />
                            View Full Node Details
                          </button>
                          <button
                            className="btn btn-secondary btn-sm"
                            onClick={() => navigate(`/nodes/${encodeURIComponent(n.nodeId)}?edit=1`)}
                          >
                            <Cpu size={14} />
                            Edit this Node's Config
                          </button>
                        </div>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          ) : !loadingStatus ? (
            <p style={{ color: 'var(--color-text-secondary)', fontSize: 13 }}>No node status available.</p>
          ) : null}
        </div>
      </div>

    </div>
  );
}
