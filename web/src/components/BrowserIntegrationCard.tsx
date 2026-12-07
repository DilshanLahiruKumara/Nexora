import React, { useCallback, useEffect, useState } from 'react';
import { Globe, CheckCircle2, AlertCircle, RefreshCw, Plus } from 'lucide-react';
import { api } from '../api';
import { NativeHostStatus } from '../types';

export const BrowserIntegrationCard: React.FC = () => {
  const [status, setStatus] = useState<NativeHostStatus | null>(null);
  const [loading, setLoading] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [browserTarget, setBrowserTarget] = useState<'chrome' | 'edge' | 'brave' | 'vivaldi' | 'opera' | 'firefox'>('chrome');
  const [extIdDraft, setExtIdDraft] = useState('');
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');

  const loadStatus = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const res = await api.getNativeHostStatus();
      setStatus(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to inspect browser registration');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    loadStatus();
  }, [loadStatus]);

  const handleSyncAll = async () => {
    setSyncing(true);
    setError('');
    setNotice('');
    try {
      const res = await api.registerNativeHost({ auto: true });
      setStatus(res);
      setNotice('Synchronized HKCU Native Messaging across all 7 browsers.');
      window.setTimeout(() => setNotice(''), 3000);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to sync native host');
    } finally {
      setSyncing(false);
    }
  };

  const handleRegisterID = async (e: React.FormEvent) => {
    e.preventDefault();
    const val = extIdDraft.trim();
    if (!val) return;
    setSyncing(true);
    setError('');
    setNotice('');
    try {
      const payload: Record<string, unknown> = { auto: true };
      if (browserTarget === 'chrome') payload.chrome_id = val;
      else if (browserTarget === 'edge') payload.edge_id = val;
      else if (browserTarget === 'brave') payload.brave_id = val;
      else if (browserTarget === 'vivaldi') payload.vivaldi_id = val;
      else if (browserTarget === 'opera') payload.opera_id = val;
      else if (browserTarget === 'firefox') payload.firefox_id = val;

      const res = await api.registerNativeHost(payload);
      setStatus(res);
      setExtIdDraft('');
      setNotice(`Registered ${browserTarget} extension ID and preserved existing origins.`);
      window.setTimeout(() => setNotice(''), 3000);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to register extension ID');
    } finally {
      setSyncing(false);
    }
  };

  const registeredCount = status?.browsers.filter((b) => b.registered && b.points_to_host && b.manifest_exists).length ?? 0;

  return (
    <div className="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900/70 p-5 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-semibold flex items-center gap-2">
            <Globe className="w-4 h-4 text-cyan-400" />
            Browser Integration Status (7 Browsers • HKCU)
          </h3>
          <p className="text-xs text-slate-500 mt-0.5">
            Zero-admin Native Messaging bridge for Chrome, Edge, Brave, Vivaldi, Opera, Chromium & Firefox.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <span className="text-[11px] font-mono px-2 py-0.5 rounded-full bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300">
            {registeredCount}/{status?.browsers.length ?? 7} Ready
          </span>
          <button
            type="button"
            onClick={handleSyncAll}
            disabled={syncing}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-cyan-500/15 hover:bg-cyan-500/25 border border-cyan-500/30 text-cyan-600 dark:text-cyan-300 text-xs font-semibold disabled:opacity-50"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${syncing || loading ? 'animate-spin' : ''}`} />
            Sync All 7 Browsers (--auto)
          </button>
        </div>
      </div>

      {notice && (
        <div className="text-xs px-3 py-2 rounded-xl bg-emerald-500/10 border border-emerald-500/30 text-emerald-400">
          {notice}
        </div>
      )}
      {error && (
        <div className="text-xs px-3 py-2 rounded-xl bg-rose-500/10 border border-rose-500/30 text-rose-400">
          {error}
        </div>
      )}

      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5 text-xs">
        {(status?.browsers || []).map((b) => {
          const ok = b.registered && b.points_to_host && b.manifest_exists;
          return (
            <div
              key={b.id}
              className="p-2.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950/60 flex items-center justify-between gap-2"
            >
              <div className="min-w-0">
                <div className="font-medium truncate">{b.name}</div>
                <div className="text-[10px] font-mono text-slate-500 uppercase">{b.kind}</div>
              </div>
              {ok ? (
                <span className="inline-flex items-center gap-1 text-[10px] font-semibold px-2 py-0.5 rounded-full bg-emerald-500/15 text-emerald-400 shrink-0">
                  <CheckCircle2 className="w-3 h-3" /> OK
                </span>
              ) : (
                <span className="inline-flex items-center gap-1 text-[10px] font-semibold px-2 py-0.5 rounded-full bg-amber-500/15 text-amber-400 shrink-0">
                  <AlertCircle className="w-3 h-3" /> {b.registered ? 'Stale' : 'Not Synced'}
                </span>
              )}
            </div>
          );
        })}
      </div>

      {status && (
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-[11px]">
          <div className="p-2.5 rounded-xl bg-slate-50 dark:bg-slate-950 border border-slate-200 dark:border-slate-800">
            <div className="text-slate-500 mb-1 font-medium">Chromium Allowed Origins</div>
            <div className="font-mono break-all text-slate-700 dark:text-slate-300">
              {status.registered_origins.chromium_origins?.length
                ? status.registered_origins.chromium_origins.join(', ')
                : 'None registered yet (register unpacked ID below or install from Store)'}
            </div>
          </div>
          <div className="p-2.5 rounded-xl bg-slate-50 dark:bg-slate-950 border border-slate-200 dark:border-slate-800">
            <div className="text-slate-500 mb-1 font-medium">Edge Allowed Origins</div>
            <div className="font-mono break-all text-slate-700 dark:text-slate-300">
              {status.registered_origins.edge_origins?.length
                ? status.registered_origins.edge_origins.join(', ')
                : 'None registered yet'}
            </div>
          </div>
          <div className="p-2.5 rounded-xl bg-slate-50 dark:bg-slate-950 border border-slate-200 dark:border-slate-800">
            <div className="text-slate-500 mb-1 font-medium">Firefox Add-on IDs</div>
            <div className="font-mono break-all text-slate-700 dark:text-slate-300">
              {status.registered_origins.firefox_ids?.join(', ') || 'nexora@dilshanlahiru.com'}
            </div>
          </div>
        </div>
      )}

      <form onSubmit={handleRegisterID} className="pt-2 border-t border-slate-200 dark:border-slate-800 flex flex-wrap items-center gap-2 text-xs">
        <select
          value={browserTarget}
          onChange={(e) => setBrowserTarget(e.target.value as typeof browserTarget)}
          className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
        >
          <option value="chrome">Chrome / Chromium Unpacked ID</option>
          <option value="edge">Edge Unpacked ID</option>
          <option value="brave">Brave Extension ID</option>
          <option value="vivaldi">Vivaldi Extension ID</option>
          <option value="opera">Opera Extension ID</option>
          <option value="firefox">Firefox Add-on ID</option>
        </select>
        <input
          type="text"
          value={extIdDraft}
          onChange={(e) => setExtIdDraft(e.target.value)}
          placeholder="32-char extension ID or chrome-extension://.../"
          className="flex-1 min-w-[220px] px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 font-mono"
        />
        <button
          type="submit"
          disabled={syncing || !extIdDraft.trim()}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-slate-800 hover:bg-slate-700 text-slate-100 font-semibold disabled:opacity-50"
        >
          <Plus className="w-3.5 h-3.5" /> Register Extension ID
        </button>
      </form>
    </div>
  );
};
