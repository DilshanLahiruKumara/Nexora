import React, { useEffect, useRef, useState } from 'react';
import {
  Sparkles,
  Globe,
  Network,
  Shield,
  ShieldCheck,
  AlertTriangle,
  RefreshCw,
  Save,
} from 'lucide-react';
import { api } from '../api';
import { RoutingMode, RoutingStatus, RoutingTestResponse, Settings } from '../types';

interface Props {
  settings: Settings | null;
  routingStatus?: RoutingStatus | null;
  onSettingsSaved: (s: Settings) => void;
  onAfterChange?: () => void;
}

export const RoutingModeCard: React.FC<Props> = ({
  settings,
  routingStatus,
  onSettingsSaved,
  onAfterChange,
}) => {
  const savedMode: RoutingMode = settings?.routing_mode || 'auto';
  const [selectedMode, setSelectedMode] = useState<RoutingMode>(savedMode);
  const [proxyUrl, setProxyUrl] = useState(settings?.proxy_url || '');
  const [proxyUser, setProxyUser] = useState(settings?.proxy_username || '');
  const [proxyPass, setProxyPass] = useState('');
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<RoutingTestResponse | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const prevSavedModeRef = useRef<RoutingMode>(savedMode);
  const prevSavedUrlRef = useRef<string>(settings?.proxy_url || '');
  const prevSavedUserRef = useRef<string>(settings?.proxy_username || '');

  useEffect(() => {
    if (!settings) return;
    const nextSavedMode: RoutingMode = settings.routing_mode || 'auto';
    if (prevSavedModeRef.current !== nextSavedMode) {
      prevSavedModeRef.current = nextSavedMode;
      setSelectedMode(nextSavedMode);
    }
    const nextUrl = settings.proxy_url || '';
    if (prevSavedUrlRef.current !== nextUrl) {
      prevSavedUrlRef.current = nextUrl;
      setProxyUrl(nextUrl);
    }
    const nextUser = settings.proxy_username || '';
    if (prevSavedUserRef.current !== nextUser) {
      prevSavedUserRef.current = nextUser;
      setProxyUser(nextUser);
    }
  }, [settings?.routing_mode, settings?.proxy_url, settings?.proxy_username]);

  if (!settings) return null;

  const validateProxyUrl = (raw: string): string | null => {
    const trimmed = raw.trim();
    if (!trimmed) {
      return 'Enter a valid proxy URL (e.g. socks5://127.0.0.1:10808 or http://127.0.0.1:10809).';
    }
    const lower = trimmed.toLowerCase();
    if (lower.includes('://')) {
      const scheme = lower.split('://')[0];
      if (!['http', 'https', 'socks5', 'socks5h'].includes(scheme)) {
        return `Unsupported proxy scheme "${scheme}". Use http://, https://, socks5://, or socks5h://.`;
      }
      if (!trimmed.split('://')[1]) {
        return 'Proxy host and port are required after scheme://.';
      }
    } else if (!trimmed.includes(':') && !trimmed.includes('.')) {
      return 'Proxy URL must look like host:port or socks5://127.0.0.1:10808.';
    }
    return null;
  };

  const saveRouting = async (
    mode: RoutingMode,
    customUrl = proxyUrl,
    customUser = proxyUser,
    customPass = proxyPass
  ) => {
    setErrorMsg(null);
    if (mode === 'custom_proxy') {
      const valErr = validateProxyUrl(customUrl);
      if (valErr) {
        setErrorMsg(valErr);
        return;
      }
    }
    setSaving(true);
    try {
      const saved = await api.saveSettings({
        ...settings,
        routing_mode: mode,
        proxy_url: customUrl.trim(),
        proxy_username: customUser.trim(),
        proxy_password: customPass || undefined,
      });
      prevSavedModeRef.current = saved.routing_mode || mode;
      prevSavedUrlRef.current = saved.proxy_url || '';
      prevSavedUserRef.current = saved.proxy_username || '';
      setSelectedMode(saved.routing_mode || mode);
      setProxyPass('');
      onSettingsSaved(saved);
      await api.probeInterfaces();
      onAfterChange?.();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const handleSelectCard = (mode: RoutingMode) => {
    setErrorMsg(null);
    setSelectedMode(mode);
    if (mode === 'custom_proxy') {
      // Only reveal inputs cleanly; wait for "Save & Activate Proxy" unless already saved & unchanged.
      return;
    }
    void saveRouting(mode);
  };

  const handleTestExitIP = async () => {
    setErrorMsg(null);
    if (selectedMode === 'custom_proxy') {
      const valErr = validateProxyUrl(proxyUrl);
      if (valErr) {
        setErrorMsg(valErr);
        return;
      }
    }
    setTesting(true);
    try {
      const res = await api.testRouting({
        routing_mode: selectedMode,
        proxy_url: proxyUrl.trim(),
        proxy_username: proxyUser.trim(),
        proxy_password: proxyPass || undefined,
      });
      setTestResult(res);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : String(err));
    } finally {
      setTesting(false);
    }
  };

  const autoResolvedLabel = (() => {
    if (!routingStatus || savedMode !== 'auto') return null;
    switch (routingStatus.reason) {
      case 'vpn_adapter':
        return `Resolved -> System VPN (${routingStatus.vpn_adapter_name || 'TUN Adapter'})`;
      case 'system_proxy':
        return `Resolved -> OS Proxy (${routingStatus.system_proxy_url || 'Active'})`;
      case 'multi_nic':
        return `Resolved -> Multi-NIC Aggregation (${routingStatus.active_nic_count} NICs)`;
      default:
        return 'Resolved -> Single Uplink (OS Default Route)';
    }
  })();

  const modes: Array<{
    id: RoutingMode;
    title: string;
    badge: string;
    desc: string;
    icon: React.ReactNode;
  }> = [
    {
      id: 'auto',
      title: 'Smart Auto',
      badge: 'Recommended',
      desc: 'Auto-uses VPN/OS Proxy if active, aggregates 2+ ISPs cleanly when direct, or follows OS routing on 1 link.',
      icon: <Sparkles className="w-4 h-4 text-emerald-400" />,
    },
    {
      id: 'direct_multi_nic',
      title: 'Direct Multi-NIC',
      badge: 'IP_UNICAST_IF',
      desc: 'Force direct physical adapter socket binding (bypasses virtual TUN/VPN adapters for raw multi-ISP aggregation).',
      icon: <Network className="w-4 h-4 text-cyan-400" />,
    },
    {
      id: 'system_vpn',
      title: 'System VPN / OS Proxy',
      badge: 'Zero Leak',
      desc: 'Force OS routing + OS DNS + Windows System Proxy (sing-tun, WireGuard, OpenVPN). Zero physical bypass.',
      icon: <Shield className="w-4 h-4 text-sky-400" />,
    },
    {
      id: 'custom_proxy',
      title: 'Custom Proxy',
      badge: 'HTTP / SOCKS5',
      desc: 'Force all downloads, media probing & DNS strictly through an explicit HTTP, HTTPS, or SOCKS5 endpoint.',
      icon: <Globe className="w-4 h-4 text-violet-400" />,
    },
  ];

  const isCustomDraftUnsaved =
    selectedMode === 'custom_proxy' &&
    (savedMode !== 'custom_proxy' ||
      proxyUrl.trim() !== (settings.proxy_url || '') ||
      proxyUser.trim() !== (settings.proxy_username || '') ||
      proxyPass !== '');

  return (
    <div className="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white/80 dark:bg-slate-900/70 p-5 space-y-4 shadow-sm">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-semibold flex items-center gap-2">
            <Shield className="w-4 h-4 text-emerald-400" />
            Network Routing &amp; VPN / Proxy Mode
          </h3>
          <p className="text-xs text-slate-500 dark:text-slate-400">
            {autoResolvedLabel ||
              'Zero-config Smart Auto protects VPN privacy and unlocks multi-ISP speed automatically'}
          </p>
        </div>

        <button
          type="button"
          onClick={handleTestExitIP}
          disabled={testing || saving}
          className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-emerald-500/15 hover:bg-emerald-500/25 text-emerald-500 dark:text-emerald-300 border border-emerald-500/30 text-xs font-semibold"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${testing ? 'animate-spin' : ''}`} />
          {testing ? 'Testing Exit IP...' : 'Test Exit IP'}
        </button>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-3">
        {modes.map((m) => {
          const selected = selectedMode === m.id;
          const activeOnBackend = savedMode === m.id;
          return (
            <button
              key={m.id}
              type="button"
              disabled={saving}
              onClick={() => handleSelectCard(m.id)}
              className={`text-left rounded-xl p-3.5 border transition ${
                selected
                  ? 'border-cyan-500 bg-cyan-500/10 ring-1 ring-cyan-500/40'
                  : 'border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-950/50 hover:border-slate-400 dark:hover:border-slate-600'
              }`}
            >
              <div className="flex items-center justify-between gap-1.5">
                <span className="inline-flex items-center gap-1.5 text-xs font-semibold">
                  {m.icon}
                  {m.title}
                </span>
                <span
                  className={`text-[10px] px-1.5 py-0.5 rounded font-mono ${
                    activeOnBackend
                      ? 'bg-emerald-500/20 text-emerald-400 border border-emerald-500/30'
                      : 'bg-slate-200 dark:bg-slate-800 text-slate-600 dark:text-slate-300'
                  }`}
                >
                  {activeOnBackend ? 'Active' : m.badge}
                </span>
              </div>
              <p className="text-[11px] text-slate-500 dark:text-slate-400 mt-1.5 leading-relaxed">
                {m.desc}
              </p>
            </button>
          );
        })}
      </div>

      {selectedMode === 'custom_proxy' && (
        <div className="space-y-3 pt-2 border-t border-slate-200 dark:border-slate-800 text-xs">
          {isCustomDraftUnsaved && (
            <div className="text-[11px] text-amber-400">
              Draft selected — enter your proxy URL below and click{' '}
              <strong>Save &amp; Activate Proxy</strong> to apply.
            </div>
          )}
          <div className="grid grid-cols-1 md:grid-cols-12 gap-3 items-end">
            <div className="md:col-span-5">
              <label className="block text-slate-500 mb-1">
                Proxy URL (<code>socks5://</code> or <code>http://</code>)
              </label>
              <input
                type="text"
                value={proxyUrl}
                onChange={(e) => setProxyUrl(e.target.value)}
                placeholder="socks5://127.0.0.1:10808"
                className="w-full px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 font-mono"
              />
            </div>
            <div className="md:col-span-3">
              <label className="block text-slate-500 mb-1">Username (optional)</label>
              <input
                type="text"
                value={proxyUser}
                onChange={(e) => setProxyUser(e.target.value)}
                placeholder="username"
                className="w-full px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
              />
            </div>
            <div className="md:col-span-2">
              <label className="block text-slate-500 mb-1">Password</label>
              <input
                type="password"
                value={proxyPass}
                onChange={(e) => setProxyPass(e.target.value)}
                placeholder={settings.has_proxy_password ? 'Saved (DPAPI)' : 'optional'}
                className="w-full px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
              />
            </div>
            <div className="md:col-span-2">
              <button
                type="button"
                disabled={saving}
                onClick={() => void saveRouting('custom_proxy', proxyUrl, proxyUser, proxyPass)}
                className="w-full inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-lg bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold"
              >
                <Save className="w-3.5 h-3.5" />
                {saving ? 'Saving...' : 'Save & Activate'}
              </button>
            </div>
          </div>
        </div>
      )}

      {errorMsg && (
        <div className="flex items-center gap-2 text-xs text-rose-400 bg-rose-500/10 border border-rose-500/30 rounded-xl px-3 py-2">
          <AlertTriangle className="w-4 h-4 shrink-0" />
          <span>{errorMsg}</span>
        </div>
      )}

      {testResult && (
        <div
          className={`flex flex-wrap items-center justify-between gap-2 text-xs rounded-xl px-3.5 py-2.5 border ${
            testResult.ok
              ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-600 dark:text-emerald-300'
              : 'bg-rose-500/10 border-rose-500/30 text-rose-500 dark:text-rose-300'
          }`}
        >
          <div className="flex items-center gap-2">
            {testResult.ok ? (
              <ShieldCheck className="w-4 h-4 shrink-0" />
            ) : (
              <AlertTriangle className="w-4 h-4 shrink-0" />
            )}
            {testResult.ok ? (
              <span>
                Verified Exit IP:{' '}
                <strong className="font-mono">{testResult.public_ip}</strong>
                {testResult.rtt_ms ? ` (${testResult.rtt_ms.toFixed(1)} ms)` : ''}
                {testResult.vpn_adapter_name ? ` • VPN: ${testResult.vpn_adapter_name}` : ''}
                {testResult.active_system_proxy
                  ? ` • OS Proxy: ${testResult.active_system_proxy}`
                  : ''}
              </span>
            ) : (
              <span>Exit IP check failed: {testResult.error || 'Unknown error'}</span>
            )}
          </div>
          <span className="font-mono text-[11px] opacity-80">
            {testResult.routing_mode}
            {testResult.reason ? ` (${testResult.reason})` : ''}
          </span>
        </div>
      )}
    </div>
  );
};
