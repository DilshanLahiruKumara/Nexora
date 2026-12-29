import React, { useCallback, useEffect, useState } from 'react';
import { Globe, CheckCircle2, AlertCircle, RefreshCw, Plus, ShieldQuestion, X, ExternalLink } from 'lucide-react';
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
  const [guideOpen, setGuideOpen] = useState(false);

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
    <div className="rounded-2xl border border-line bg-surface p-5 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-semibold flex items-center gap-2">
            <Globe className="w-4 h-4 text-accent" />
            Browser Integration Status (7 Browsers • HKCU)
          </h3>
          <p className="text-xs text-fg3 mt-0.5">
            Connects Nexora to Chrome, Edge, Brave, Vivaldi, Opera, Chromium and Firefox.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-hover text-fg2">
            {registeredCount}/{status?.browsers.length ?? 7} Ready
          </span>
          <button
            type="button"
            onClick={() => setGuideOpen(true)}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-line hover:bg-hover text-xs font-medium"
          >
            <ShieldQuestion className="w-3.5 h-3.5 text-accent" />
            Setup &amp; Incognito Guide
          </button>
          <button
            type="button"
            onClick={handleSyncAll}
            disabled={syncing}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-accent/10 hover:bg-accent/10 border border-accent/30 text-accent text-xs font-semibold disabled:opacity-50"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${syncing || loading ? 'animate-spin' : ''}`} />
            Sync All 7 Browsers (--auto)
          </button>
        </div>
      </div>

      {notice && (
        <div className="text-xs px-3 py-2 rounded-xl bg-ok/10 border border-ok/30 text-ok">
          {notice}
        </div>
      )}
      {error && (
        <div className="text-xs px-3 py-2 rounded-xl bg-bad/10 border border-bad/30 text-bad">
          {error}
        </div>
      )}

      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5 text-xs">
        {(status?.browsers || []).map((b) => {
          const ok = b.registered && b.points_to_host && b.manifest_exists;
          return (
            <div
              key={b.id}
              className="p-2.5 rounded-xl border border-line bg-surface flex items-center justify-between gap-2"
            >
              <div className="min-w-0">
                <div className="font-medium truncate">{b.name}</div>
                <div className="text-[10px] font-mono text-fg3">{b.kind}</div>
              </div>
              {ok ? (
                <span className="inline-flex items-center gap-1 text-[10px] font-semibold px-2 py-0.5 rounded bg-ok/10 text-ok shrink-0">
                  <CheckCircle2 className="w-3 h-3" /> OK
                </span>
              ) : (
                <span className="inline-flex items-center gap-1 text-[10px] font-semibold px-2 py-0.5 rounded bg-warn/10 text-warn shrink-0">
                  <AlertCircle className="w-3 h-3" /> {b.registered ? 'Stale' : 'Not Synced'}
                </span>
              )}
            </div>
          );
        })}
      </div>

      {status && (
        <div className="p-3 rounded-xl border border-accent/30 bg-accent/10 space-y-2 text-xs">
          <div className="font-semibold text-accent">
            Official Browser Stores (Pre-Trusted &amp; Auto-Synced)
          </div>
          <div className="flex flex-wrap gap-2">
            <a
              href="https://chromewebstore.google.com/detail/acndbinkfmakejpabikfkhhbmmbbicii"
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-line bg-surface hover:border-accent/30 font-medium"
            >
              <ExternalLink className="w-3.5 h-3.5 text-accent" />
              Chrome / Brave / Opera / Vivaldi
            </a>
            <a
              href="https://microsoftedge.microsoft.com/addons/detail/odpeamgoacnacdcoejdfdecohgjpmafm"
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-line bg-surface hover:border-accent/30 font-medium"
            >
              <ExternalLink className="w-3.5 h-3.5 text-accent" />
              Microsoft Edge Add-ons
            </a>
            <a
              href="https://addons.mozilla.org/addon/nexora-download-manager/"
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-line bg-surface hover:border-accent/30 font-medium"
            >
              <ExternalLink className="w-3.5 h-3.5 text-accent" />
              Mozilla Firefox Add-ons
            </a>
          </div>
        </div>
      )}

      {status && (
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-[11px]">
          <div className="p-2.5 rounded-xl bg-surface border border-line">
            <div className="text-fg3 mb-1 font-medium">Chromium Allowed Origins</div>
            <div className="font-mono break-all text-fg2">
              {status.registered_origins.chromium_origins?.length
                ? status.registered_origins.chromium_origins.join(', ')
                : 'None registered yet (register unpacked ID below or install from Store)'}
            </div>
          </div>
          <div className="p-2.5 rounded-xl bg-surface border border-line">
            <div className="text-fg3 mb-1 font-medium">Edge Allowed Origins</div>
            <div className="font-mono break-all text-fg2">
              {status.registered_origins.edge_origins?.length
                ? status.registered_origins.edge_origins.join(', ')
                : 'None registered yet'}
            </div>
          </div>
          <div className="p-2.5 rounded-xl bg-surface border border-line">
            <div className="text-fg3 mb-1 font-medium">Firefox Add-on IDs</div>
            <div className="font-mono break-all text-fg2">
              {status.registered_origins.firefox_ids?.join(', ') || 'nexora@dilshanlahiru.com'}
            </div>
          </div>
        </div>
      )}

      <form onSubmit={handleRegisterID} className="pt-2 border-t border-line flex flex-wrap items-center gap-2 text-xs">
        <select
          value={browserTarget}
          onChange={(e) => setBrowserTarget(e.target.value as typeof browserTarget)}
          className="px-2.5 py-1.5 rounded-lg border border-line bg-surface"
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
          className="flex-1 min-w-[220px] px-3 py-1.5 rounded-lg border border-line bg-surface font-mono"
        />
        <button
          type="submit"
          disabled={syncing || !extIdDraft.trim()}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-hover hover:bg-line text-fg font-semibold disabled:opacity-50"
        >
          <Plus className="w-3.5 h-3.5" /> Register Extension ID
        </button>
      </form>

      {guideOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
          <div className="w-full max-w-lg rounded-2xl border border-line bg-canvas text-fg shadow-dialog overflow-hidden">
            <div className="flex items-center justify-between px-5 py-3.5 border-b border-line">
              <div className="flex items-center gap-2 text-sm font-bold">
                <ShieldQuestion className="w-4 h-4 text-accent" />
                Browser Setup &amp; Private/Incognito Guide
              </div>
              <button
                type="button"
                onClick={() => setGuideOpen(false)}
                className="p-1 rounded-lg text-fg3 hover:bg-hover"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 space-y-3 text-xs leading-relaxed">
              <div className="p-3 rounded-xl bg-surface border border-line space-y-1">
                <div className="font-semibold text-accent">1. Install or Load the Extension</div>
                <p className="text-fg2">
                  Open <code className="text-accent">chrome://extensions</code>, <code className="text-accent">edge://extensions</code>, <code className="text-accent">brave://extensions</code>, or <code className="text-accent">about:debugging</code> (Firefox) and load or install the Nexora MV3 extension.
                </p>
              </div>
              <div className="p-3 rounded-xl bg-surface border border-line space-y-1">
                <div className="font-semibold text-accent">2. Register Unpacked ID (Dev Builds Only)</div>
                <p className="text-fg2">
                  Copy the 32-character Extension ID from your browser extensions page, paste it into the form below, and click <strong>Register Extension ID</strong>.
                </p>
              </div>
              <div className="p-3 rounded-xl bg-surface border border-line space-y-1">
                <div className="font-semibold text-accent">3. Enable in Incognito / InPrivate</div>
                <p className="text-fg2">
                  Click <strong>Details</strong> on Nexora in Chrome/Edge/Brave and toggle <strong>Allow in Incognito</strong> / <strong>Allow in InPrivate</strong> (in Firefox Add-ons: <strong>Run in Private Windows &rarr; Allow</strong>).
                </p>
              </div>
              <div className="p-3 rounded-xl bg-surface border border-line space-y-1">
                <div className="font-semibold text-accent">4. Pin Toolbar Companion</div>
                <p className="text-fg2">
                  Click the browser puzzle icon and pin <strong>Nexora</strong> to reach detected media, route status, and capture settings.
                </p>
              </div>
            </div>
            <div className="px-5 py-3 border-t border-line flex justify-end">
              <button
                type="button"
                onClick={() => setGuideOpen(false)}
                className="px-4 py-1.5 rounded-xl bg-accent text-white font-semibold text-xs"
              >
                Got It
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
