import React, { useEffect, useRef, useState } from 'react';
import { Check } from 'lucide-react';
import { formatSpeed, unitLabel } from '../format';
import { PoliteTelemetry, RoutingMode, RoutingStatus, Settings, UpdateStatus } from '../types';
import { SpeedPoint, Sparkline, ThroughputChart } from './SpeedGraph';

interface Props {
  connected: boolean;
  settings: Settings | null;
  routingStatus: RoutingStatus | null;
  onSaveSettings: (next: Settings) => Promise<void>;
  onOpenSettings: () => void;
  activeCount: number;
  queuedCount: number;
  points: SpeedPoint[];
  ifaceNames: string[];
  polite: PoliteTelemetry | null;
  updateStatus: UpdateStatus | null;
  checkingUpdate: boolean;
  onVersion: () => void;
}

const ROUTES: { mode: RoutingMode; label: string; detail: string }[] = [
  { mode: 'auto', label: 'Auto', detail: 'Uses your VPN when one is on, otherwise connects directly' },
  { mode: 'direct_multi_nic', label: 'Direct', detail: 'Physical adapters, combined' },
  { mode: 'system_vpn', label: 'VPN', detail: 'Follows your VPN or Windows proxy' },
  { mode: 'custom_proxy', label: 'Proxy', detail: 'Your own HTTP or SOCKS5 proxy' },
];

const CAPS_MB = [0, 2, 5, 10, 25];

const item = 'inline-flex h-full items-center gap-1.5 whitespace-nowrap px-1.5';
const button = `${item} rounded hover:bg-hover hover:text-fg`;

type Panel = 'speed' | 'limit' | 'route';

export const StatusBar: React.FC<Props> = (p) => {
  const [panel, setPanel] = useState<Panel | null>(null);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const bar = useRef<HTMLElement>(null);

  useEffect(() => {
    if (!panel) return;
    const onPointer = (e: PointerEvent) => {
      if (!bar.current?.contains(e.target as Node)) setPanel(null);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return;
      if (e.key !== 'Escape') {
        if (['Delete', 'Enter', ' ', 'ArrowUp', 'ArrowDown'].includes(e.key)) e.stopPropagation();
        return;
      }
      e.stopPropagation();
      setPanel(null);
    };
    window.addEventListener('pointerdown', onPointer, true);
    window.addEventListener('keydown', onKey, true);
    return () => {
      window.removeEventListener('pointerdown', onPointer, true);
      window.removeEventListener('keydown', onKey, true);
    };
  }, [panel]);

  const toggle = (next: Panel) => {
    setError('');
    setPanel((current) => (current === next ? null : next));
  };

  const save = async (patch: Partial<Settings>) => {
    if (!p.settings || saving) return;
    setSaving(true);
    setError('');
    try {
      await p.onSaveSettings({ ...p.settings, ...patch });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save');
    } finally {
      setSaving(false);
    }
  };

  const mode = p.settings?.routing_mode || 'auto';
  const route = ROUTES.find((r) => r.mode === mode) || ROUTES[0];
  const speed = p.points[p.points.length - 1]?.totalBps ?? 0;
  const version = p.updateStatus?.current_version?.replace(/^v/i, '');
  const limit = p.settings?.global_limit_bps ?? 0;
  const adaptive = Boolean(p.settings?.polite?.enabled);

  const popover = (side: 'left' | 'right', width: string, label: string, children: React.ReactNode) => (
    <div
      role="dialog"
      aria-label={label}
      className={`absolute bottom-[30px] z-30 ${side === 'left' ? 'left-1' : 'right-1'} ${width} max-w-[calc(100vw-1rem)] max-h-[calc(100vh-40px)] overflow-y-auto rounded-lg border border-line bg-raised p-1 text-xs text-fg shadow-dialog`}
    >
      {children}
      {error && <p className="px-2 py-1 text-bad">{error}</p>}
    </div>
  );

  const option = (key: string | number, selected: boolean, content: React.ReactNode, run: () => void, disabled = false) => (
    <button
      key={key}
      type="button"
      aria-pressed={selected}
      disabled={disabled || saving || !p.settings}
      onClick={run}
      className="flex w-full items-center gap-2 rounded px-2 py-1 text-left hover:bg-hover disabled:pointer-events-none disabled:opacity-40"
    >
      <Check className={`h-3.5 w-3.5 shrink-0 text-accent ${selected ? '' : 'invisible'}`} />
      <span className="min-w-0 flex-1">{content}</span>
    </button>
  );

  return (
    <footer ref={bar} className="relative flex h-[26px] shrink-0 items-center gap-1 border-t border-line bg-sidebar px-1.5 text-[11px] text-fg2">
      <span className={item}>
        <span className={`h-1.5 w-1.5 rounded-full ${p.connected ? 'bg-dot-done' : 'bg-dot-fail'}`} />
        {p.connected ? 'Ready' : 'Disconnected'}
      </span>
      <button
        type="button"
        className={button}
        onClick={() => toggle('route')}
        aria-expanded={panel === 'route'}
        title={['Route', p.routingStatus?.vpn_adapter_name, p.routingStatus?.exit_ip].filter(Boolean).join(' · ')}
      >
        {route.label}
      </button>

      <span className={`${item} mx-auto hidden md:inline-flex`}>
        {p.activeCount} active · {p.queuedCount} queued
      </span>

      <div className="ml-auto flex h-full items-center gap-1 md:ml-0">
        <button
          type="button"
          className={button}
          onClick={() => toggle('speed')}
          aria-expanded={panel === 'speed'}
          title="Throughput and latency"
        >
          <span className="hidden sm:inline"><Sparkline points={p.points} /></span>
          {formatSpeed(speed)}
        </button>
        {limit > 0 && (
          <button type="button" className={button} onClick={() => toggle('limit')} title="Speed cap">
            Limit {formatSpeed(limit)}
          </button>
        )}
        <button
          type="button"
          className={button}
          onClick={() => toggle('limit')}
          disabled={!p.settings}
          aria-expanded={panel === 'limit'}
          title="Speed cap and Adaptive Limit"
        >
          <span className={`h-1.5 w-1.5 rounded-full ${adaptive ? 'bg-dot-wait' : 'bg-fg3'}`} />
          <span className="hidden sm:inline">Adaptive Limit</span><span className="sm:hidden">Adaptive</span> {adaptive ? 'On' : 'Off'}
        </button>
        <button type="button" className={button + " hidden sm:inline-flex"} onClick={p.onVersion} disabled={p.checkingUpdate}>
          {p.checkingUpdate
            ? 'Checking…'
            : p.updateStatus?.update_available
            ? `Update v${p.updateStatus.latest_version}`
            : version
            ? `v${version}`
            : 'Check for updates'}
        </button>
      </div>

      {panel === 'route' &&
        popover(
          'left',
          'w-72',
          'Routing',
          <>
            {ROUTES.map((r) =>
              option(
                r.mode,
                r.mode === mode,
                <>
                  <span className="block font-medium">{r.label}</span>
                  <span className="block text-fg2">{r.detail}</span>
                </>,
                () => save({ routing_mode: r.mode }),
                r.mode === 'custom_proxy' && !p.settings?.proxy_url
              )
            )}
            <button
              type="button"
              className="w-full rounded border-t border-line px-2 py-1 text-left text-accent hover:bg-hover"
              onClick={() => {
                setPanel(null);
                p.onOpenSettings();
              }}
            >
              Routing settings…
            </button>
          </>
        )}

      {panel === 'speed' &&
        popover(
          'right',
          'w-[440px]',
          'Throughput',
          <ThroughputChart points={p.points} ifaceNames={p.ifaceNames} polite={p.polite} />
        )}

      {panel === 'limit' &&
        popover(
          'right',
          'w-60',
          'Speed limit',
          <>
            <p className="px-2 py-1 font-semibold">Speed cap for all downloads</p>
            {CAPS_MB.map((mb) =>
              option(
                mb,
                limit === mb * 1024 * 1024,
                mb ? `${mb} ${unitLabel('MB')}/s` : 'Unlimited',
                () => save({ global_limit_bps: mb * 1024 * 1024 })
              )
            )}
            <div className="mt-1 border-t border-line pt-1">
              {option(
                'adaptive',
                adaptive,
                <>
                  <span className="block font-medium">Adaptive Limit</span>
                  <span className="block text-fg2">
                    Slows down when latency rises
                    {adaptive && p.polite && p.polite.current_rtt_ms > 0
                      ? ` · ${p.polite.current_rtt_ms.toFixed(0)} ms now`
                      : ''}
                  </span>
                </>,
                () => p.settings && save({ polite: { ...p.settings.polite, enabled: !adaptive } })
              )}
            </div>
          </>
        )}
    </footer>
  );
};
