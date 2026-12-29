import React from 'react';
import { formatSpeed } from '../format';
import { PoliteTelemetry, RoutingStatus, Settings, UpdateStatus } from '../types';
import { SpeedPoint, Sparkline } from './SpeedGraph';

interface Props {
  connected: boolean;
  settings: Settings | null;
  routingStatus: RoutingStatus | null;
  onOpenNetwork: () => void;
  activeCount: number;
  queuedCount: number;
  points: SpeedPoint[];
  chartOpen: boolean;
  onToggleChart: () => void;
  polite: PoliteTelemetry | null;
  onTogglePolite: () => void;
  updateStatus: UpdateStatus | null;
  checkingUpdate: boolean;
  onVersion: () => void;
}

const ROUTE_LABELS = {
  auto: 'Auto',
  direct_multi_nic: 'Direct',
  system_vpn: 'VPN',
  custom_proxy: 'Proxy',
} as const;

const item = 'inline-flex h-full items-center gap-1.5 whitespace-nowrap px-1.5';
const button = `${item} rounded hover:bg-hover hover:text-fg`;

export const StatusBar: React.FC<Props> = (p) => {
  const mode = p.settings?.routing_mode || 'auto';
  const routeDetail = [ROUTE_LABELS[mode], p.routingStatus?.vpn_adapter_name, p.routingStatus?.exit_ip]
    .filter(Boolean)
    .join(' · ');
  const speed = p.points[p.points.length - 1]?.totalBps ?? 0;
  const version = p.updateStatus?.current_version?.replace(/^v/i, '');
  const limit = p.settings?.global_limit_bps ?? 0;

  return (
    <footer className="flex h-[26px] shrink-0 items-center gap-1 border-t border-line bg-sidebar px-1.5 text-[11px] text-fg2">
      <span className={item}>
        <span className={`h-1.5 w-1.5 rounded-full ${p.connected ? 'bg-dot-done' : 'bg-dot-fail'}`} />
        {p.connected ? 'Ready' : 'Disconnected'}
      </span>
      <button type="button" className={button} onClick={p.onOpenNetwork} title={`Route: ${routeDetail}`}>
        {ROUTE_LABELS[mode]}
      </button>

      <span className={`${item} mx-auto hidden sm:inline-flex`}>
        {p.activeCount} active · {p.queuedCount} queued
      </span>

      <div className="ml-auto flex h-full items-center gap-1 sm:ml-0">
        <button
          type="button"
          className={button}
          onClick={p.onToggleChart}
          aria-expanded={p.chartOpen}
          title="Show throughput chart"
        >
          <Sparkline points={p.points} />
          {formatSpeed(speed)}
        </button>
        {limit > 0 && <span className={`${item} hidden md:inline-flex`}>Limit {formatSpeed(limit)}</span>}
        <button
          type="button"
          className={button}
          onClick={p.onTogglePolite}
          disabled={!p.settings}
          aria-pressed={Boolean(p.settings?.polite?.enabled)}
          title="Adaptive Speed Limit: slows downloads when your connection latency rises"
        >
          <span
            className={`h-1.5 w-1.5 rounded-full ${p.settings?.polite?.enabled ? 'bg-dot-wait' : 'bg-fg3'}`}
          />
          Adaptive Limit {p.settings?.polite?.enabled ? 'On' : 'Off'}
          {p.polite?.enabled && p.polite.current_rtt_ms > 0 && ` · ${p.polite.current_rtt_ms.toFixed(0)} ms`}
        </button>
        <button type="button" className={button} onClick={p.onVersion} disabled={p.checkingUpdate}>
          {p.checkingUpdate
            ? 'Checking…'
            : p.updateStatus?.update_available
            ? `Update v${p.updateStatus.latest_version}`
            : version
            ? `v${version}`
            : 'Check for updates'}
        </button>
      </div>
    </footer>
  );
};
