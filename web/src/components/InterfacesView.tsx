import React, { useState } from 'react';
import { RefreshCw, Wifi, Usb, Network, ShieldCheck, Shield, Globe } from 'lucide-react';
import { api } from '../api';
import { formatBytes } from '../format';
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
    if (kind === 'vpn') return <Shield className="w-5 h-5 text-emerald-400" />;
    if (kind === 'proxy') return <Globe className="w-5 h-5 text-violet-400" />;
    if (kind === 'wifi') return <Wifi className="w-5 h-5 text-cyan-400" />;
    if (kind === 'usb_tether' || kind === 'cellular') return <Usb className="w-5 h-5 text-amber-400" />;
    return <Network className="w-5 h-5 text-emerald-400" />;
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold">Interfaces &amp; Boost Budgets</h2>
          <p className="text-xs text-slate-500 dark:text-slate-400">
            Driverless OS socket binding via IP_UNICAST_IF + per-interface Geo-DNS &amp; DoH
          </p>
        </div>
        <button
          type="button"
          onClick={handleReprobe}
          disabled={probing}
          className="inline-flex items-center gap-2 px-4 py-2 rounded-xl bg-slate-200 dark:bg-slate-800 hover:bg-slate-300 dark:hover:bg-slate-700 text-sm font-medium"
        >
          <RefreshCw className={`w-4 h-4 ${probing ? 'animate-spin' : ''}`} />
          {probing ? 'Probing...' : 'Re-Probe Interfaces'}
        </button>
      </div>

      <RoutingModeCard
        settings={settings}
        routingStatus={routingStatus}
        onSettingsSaved={onSettingsSaved}
        onAfterChange={onRefresh}
      />

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        {interfaces.map((ov) => {
          const pref = settings?.interface_prefs[ov.stable_id] ?? ov.pref;
          const capMB = Math.round((pref.cap_bytes || 0) / (1024 * 1024));
          const limitMBs = Math.round((pref.rate_limit_bps || 0) / (1000 * 1000));

          return (
            <div
              key={ov.stable_id}
              className="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white/80 dark:bg-slate-900/70 p-5 space-y-4 shadow-sm"
            >
              <div className="flex items-start justify-between gap-3">
                <div className="flex items-start gap-3">
                  <div className="p-2.5 rounded-xl bg-slate-100 dark:bg-slate-800/80">
                    {renderIcon(ov.interface.kind)}
                  </div>
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="font-semibold">{ov.interface.friendly_name}</span>
                      <span className="text-[11px] px-2 py-0.5 rounded-full bg-slate-100 dark:bg-slate-800 text-slate-500 dark:text-slate-300">
                        #{ov.interface.if_index} &bull; {ov.interface.kind}
                      </span>
                      {ov.interface.likely_metered && (
                        <span className="text-[11px] px-2 py-0.5 rounded-full bg-amber-500/15 text-amber-400 border border-amber-500/30">
                          Metered
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                      {ov.interface.description}
                    </div>
                  </div>
                </div>

                <label className="inline-flex items-center gap-2 cursor-pointer text-xs font-medium">
                  <input
                    type="checkbox"
                    checked={pref.enabled}
                    onChange={(e) => updatePref(ov.stable_id, { enabled: e.target.checked })}
                    className="w-4 h-4 accent-cyan-500 rounded"
                  />
                  Active
                </label>
              </div>

              <div className="grid grid-cols-2 sm:grid-cols-3 gap-3 text-xs bg-slate-50 dark:bg-slate-950/60 rounded-xl p-3">
                <div>
                  <div className="text-slate-500">Local IPv4</div>
                  <div className="font-mono font-medium">{ov.interface.local_ipv4 || '-'}</div>
                </div>
                <div>
                  <div className="text-slate-500">Public Egress IP</div>
                  <div className="font-mono font-medium text-cyan-400">{ov.public_ip || 'Unprobed'}</div>
                </div>
                <div>
                  <div className="text-slate-500">Probe RTT</div>
                  <div className="font-mono font-medium">
                    {ov.rtt_ms > 0 ? `${ov.rtt_ms.toFixed(1)} ms` : '-'}
                  </div>
                </div>
                <div>
                  <div className="text-slate-500">OS Rx Total</div>
                  <div className="font-mono">{formatBytes(ov.counters.rx_bytes)}</div>
                </div>
                <div>
                  <div className="text-slate-500">OS Tx Total</div>
                  <div className="font-mono">{formatBytes(ov.counters.tx_bytes)}</div>
                </div>
                <div>
                  <div className="text-slate-500">Stable ID</div>
                  <div className="font-mono truncate" title={ov.stable_id}>
                    {ov.stable_id}
                  </div>
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3 text-xs">
                <div>
                  <label className="block text-slate-500 mb-1">
                    Per-Job Data Cap (MiB, 0 = unlimited)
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
                    className="w-full px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 font-mono"
                  />
                </div>
                <div>
                  <label className="block text-slate-500 mb-1">
                    Speed Limit (MB/s, 0 = unlimited)
                  </label>
                  <input
                    type="number"
                    min={0}
                    step={1}
                    defaultValue={limitMBs}
                    onBlur={(e) =>
                      updatePref(ov.stable_id, {
                        rate_limit_bps: Math.max(0, Number(e.target.value) || 0) * 1000 * 1000,
                      })
                    }
                    className="w-full px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 font-mono"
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
        <div className="flex items-start gap-2.5 rounded-xl border border-cyan-500/30 bg-cyan-500/10 p-3.5 text-xs text-cyan-700 dark:text-cyan-300">
          <ShieldCheck className="w-4 h-4 shrink-0 mt-0.5" />
          <span>
            Connect a second distinct ISP uplink (such as USB Tethering or a second router) and click{' '}
            <strong>Re-Probe Interfaces</strong> to unlock live multi-network bandwidth aggregation.
          </span>
        </div>
      )}
    </div>
  );
};
