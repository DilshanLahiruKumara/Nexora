import React, { useState } from 'react';
import { RefreshCw, Wifi, Usb, Network, ShieldCheck, Shield, Globe } from 'lucide-react';
import { api } from '../api';
import { formatBytes, unitLabel } from '../format';
import { InterfaceOverview, InterfacePref, RoutingStatus, Settings } from '../types';
import { RoutingModeCard } from './RoutingModeCard';

interface Props {
  interfaces: InterfaceOverview[];
  settings: Settings | null;
  routingStatus?: RoutingStatus | null;
  onRefresh: () => void;
  onSettingsSaved: (s: Settings) => void;
}

export const InterfacesView: React.FC<Props> = ({
  interfaces,
  settings,
  routingStatus,
  onRefresh,
  onSettingsSaved,
}) => {
  const [probing, setProbing] = useState(false);

  const handleReprobe = async () => {
    setProbing(true);
    try {
      await api.probeInterfaces();
      onRefresh();
    } finally {
      setProbing(false);
    }
  };

  const updatePref = async (stableId: string, patch: Partial<InterfacePref>) => {
    if (!settings) return;
    const prev = settings.interface_prefs[stableId] ?? {
      enabled: true,
      cap_bytes: 0,
      rate_limit_bps: 0,
    };
    const next: Settings = {
      ...settings,
      interface_prefs: {
        ...settings.interface_prefs,
        [stableId]: { ...prev, ...patch },
      },
    };
    const saved = await api.saveSettings(next);
    onSettingsSaved(saved);
  };

  const renderIcon = (kind: string) => {
    if (kind === 'vpn') return <Shield className="w-5 h-5 text-ok" />;
    if (kind === 'proxy') return <Globe className="w-5 h-5 text-accent" />;
    if (kind === 'wifi') return <Wifi className="w-5 h-5 text-accent" />;
    if (kind === 'usb_tether' || kind === 'cellular') return <Usb className="w-5 h-5 text-warn" />;
    return <Network className="w-5 h-5 text-ok" />;
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold">Adapters &amp; Data Limits</h2>
          <p className="text-xs text-fg3">
            Choose which connections Nexora uses and how much data each may use
          </p>
        </div>
        <button
          type="button"
          onClick={handleReprobe}
          disabled={probing}
          className="inline-flex items-center gap-2 px-4 py-2 rounded-md bg-hover hover:bg-line text-sm font-medium"
        >
          <RefreshCw className={`w-4 h-4 ${probing ? 'animate-spin' : ''}`} />
          {probing ? 'Probing...' : 'Refresh Adapters'}
        </button>
      </div>

      <RoutingModeCard
        settings={settings}
        routingStatus={routingStatus}
        onSettingsSaved={onSettingsSaved}
        onAfterChange={onRefresh}
      />

      <div className="divide-y divide-line">
        {interfaces.map((ov) => {
          const pref = settings?.interface_prefs[ov.stable_id] ?? ov.pref;
          const capMB = Math.round((pref.cap_bytes || 0) / (1024 * 1024));
          const limitMBs = Number(((pref.rate_limit_bps || 0) / (1024 * 1024)).toFixed(2));
          // Auto with one adapter follows the OS route, so it cannot be switched off.
          const locked = routingStatus?.reason === 'single_nic_os_default' && interfaces.length === 1;

          return (
            <div
              key={ov.stable_id}
              className="py-4 space-y-3"
            >
              <div className="flex items-start justify-between gap-3">
                <div className="flex items-start gap-3">
                  <div className="p-2.5 rounded-md bg-hover">
                    {renderIcon(ov.interface.kind)}
                  </div>
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="font-semibold">{ov.interface.friendly_name}</span>
                      <span className="text-[11px] px-2 py-0.5 rounded bg-hover text-fg3 text-fg2">
                        #{ov.interface.if_index} &bull; {ov.interface.kind}
                      </span>
                      {ov.interface.likely_metered && (
                        <span className="text-[11px] px-2 py-0.5 rounded bg-warn/10 text-warn border border-warn/30">
                          Metered
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-fg3 mt-0.5">
                      {ov.interface.description}
                    </div>
                  </div>
                </div>

                <label
                  className={`inline-flex items-center gap-2 text-xs font-medium ${locked ? '' : 'cursor-pointer'}`}
                  title={locked ? 'Your only connection, so Auto always uses it' : undefined}
                >
                  <input
                    type="checkbox"
                    checked={locked || pref.enabled}
                    disabled={locked}
                    onChange={(e) => updatePref(ov.stable_id, { enabled: e.target.checked })}
                    className="w-4 h-4 accent-accent rounded"
                  />
                  Active
                </label>
              </div>

              <div className="grid grid-cols-2 sm:grid-cols-3 gap-3 text-xs border-y border-line py-3">
                <div>
                  <div className="text-fg3">Local IPv4</div>
                  <div className="font-mono font-medium">{ov.interface.local_ipv4 || '-'}</div>
                </div>
                <div>
                  <div className="text-fg3">Public IP</div>
                  <div className="font-mono font-medium text-accent">{ov.public_ip || 'Not checked'}</div>
                </div>
                <div>
                  <div className="text-fg3">Latency</div>
                  <div className="font-mono font-medium">
                    {ov.rtt_ms > 0 ? `${ov.rtt_ms.toFixed(1)} ms` : '-'}
                  </div>
                </div>
                <div>
                  <div className="text-fg3">Received</div>
                  <div className="font-mono">{formatBytes(ov.counters.rx_bytes)}</div>
                </div>
                <div>
                  <div className="text-fg3">Sent</div>
                  <div className="font-mono">{formatBytes(ov.counters.tx_bytes)}</div>
                </div>
                <div>
                  <div className="text-fg3">Adapter ID</div>
                  <div className="font-mono truncate" title={ov.stable_id}>
                    {ov.stable_id}
                  </div>
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3 text-xs">
                <div>
                  <label className="block text-fg3 mb-1">
                    Data Limit per Download ({unitLabel('MB')}, 0 = unlimited)
                  </label>
                  <input
                    type="number"
                    min={0}
                    step={50}
                    defaultValue={capMB}
                    onBlur={(e) =>
                      updatePref(ov.stable_id, {
                        cap_bytes: Math.max(0, Number(e.target.value) || 0) * 1024 * 1024,
                      })
                    }
                    className="w-full px-3 py-1.5 rounded border border-line bg-surface font-mono"
                  />
                </div>
                <div>
                  <label className="block text-fg3 mb-1">
                    Speed Limit ({unitLabel('MB')}/s, 0 = unlimited)
                  </label>
                  <input
                    type="number"
                    min={0}
                    step={1}
                    defaultValue={limitMBs}
                    onBlur={(e) =>
                      updatePref(ov.stable_id, {
                        rate_limit_bps: Math.round(Math.max(0, Number(e.target.value) || 0) * 1024 * 1024),
                      })
                    }
                    className="w-full px-3 py-1.5 rounded border border-line bg-surface font-mono"
                  />
                </div>
              </div>
            </div>
          );
        })}
      </div>

      {(routingStatus?.effective_mode === 'direct_multi_nic' ||
        settings?.routing_mode === 'direct_multi_nic' ||
        routingStatus?.reason === 'single_nic_os_default') &&
        interfaces.length < 2 && (
        <div className="flex items-start gap-2.5 rounded-md border border-accent/30 bg-accent/10 p-3.5 text-xs text-accent">
          <ShieldCheck className="w-4 h-4 shrink-0 mt-0.5" />
          <span>
            Connect another network, such as a phone over USB or a second router, and click{' '}
            <strong>Refresh Adapters</strong> to use both at once.
          </span>
        </div>
      )}
    </div>
  );
};
