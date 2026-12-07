import React, { useState } from 'react';
import {
  ArrowDownToLine,
  CheckCircle2,
  ExternalLink,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  X,
  AlertTriangle,
} from 'lucide-react';
import { api } from '../api';
import { formatBytes } from '../format';
import { UpdateStatus } from '../types';

interface BannerProps {
  status: UpdateStatus | null;
  dismissed: boolean;
  onDismiss: () => void;
  onOpenModal: () => void;
}

export const UpdateBanner: React.FC<BannerProps> = ({
  status,
  dismissed,
  onDismiss,
  onOpenModal,
}) => {
  if (!status || !status.update_available || dismissed) return null;

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 rounded-xl bg-gradient-to-r from-cyan-500/15 via-sky-500/10 to-emerald-500/15 border border-cyan-500/35 text-xs">
      <div className="flex items-center gap-2.5 min-w-0">
        <Sparkles className="w-4 h-4 text-cyan-400 shrink-0" />
        <div className="truncate">
          <span className="font-semibold text-cyan-700 dark:text-cyan-300">
            Nexora v{status.latest_version} is available
          </span>
          <span className="text-slate-600 dark:text-slate-300 ml-2">
            (current v{status.current_version} • SHA-256 verified update)
          </span>
        </div>
      </div>
      <div className="flex items-center gap-2 shrink-0">
        {status.state === 'downloading' && (
          <span className="font-mono text-cyan-600 dark:text-cyan-300">
            {status.progress_percent.toFixed(0)}%
          </span>
        )}
        <button
          type="button"
          onClick={onOpenModal}
          className="px-3 py-1 rounded-lg bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold transition"
        >
          {status.state === 'verified' ? 'Install Update' : 'Review & Update'}
        </button>
        <button
          type="button"
          onClick={onDismiss}
          title="Dismiss update banner"
          className="p-1 rounded-lg text-slate-500 hover:text-slate-200 hover:bg-slate-800/60"
        >
          <X className="w-3.5 h-3.5" />
        </button>
      </div>
    </div>
  );
};

interface ModalProps {
  open: boolean;
  status: UpdateStatus | null;
  onClose: () => void;
  onStatusUpdated: (st: UpdateStatus) => void;
}

export const UpdateModal: React.FC<ModalProps> = ({
  open,
  status,
  onClose,
  onStatusUpdated,
}) => {
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState('');

  if (!open || !status) return null;

  const isDownloading = status.state === 'downloading';
  const isVerified = status.state === 'verified';
  const isInstalling = status.state === 'installing';
  const isPortable = status.install_kind === 'portable';

  const handleCheck = async () => {
    setBusy(true);
    setLocalError('');
    try {
      const res = await api.checkUpdate();
      onStatusUpdated(res);
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : 'Update check failed');
    } finally {
      setBusy(false);
    }
  };

  const handleDownload = async () => {
    setBusy(true);
    setLocalError('');
    try {
      const res = await api.downloadUpdate();
      onStatusUpdated(res);
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : 'Failed to start download');
    } finally {
      setBusy(false);
    }
  };

  const handleInstall = async () => {
    setBusy(true);
    setLocalError('');
    try {
      const res = await api.installUpdate();
      onStatusUpdated(res);
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : 'Failed to launch installer');
    } finally {
      setBusy(false);
    }
  };

  const displayError = localError || status.error;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/70 backdrop-blur-sm p-4">
      <div className="w-full max-w-xl rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 shadow-2xl overflow-hidden">
        <div className="flex items-center justify-between px-5 py-4 border-b border-slate-200 dark:border-slate-800">
          <div className="flex items-center gap-2.5">
            <ShieldCheck className="w-5 h-5 text-cyan-400" />
            <div>
              <h3 className="text-sm font-bold">
                {status.update_available
                  ? `Nexora Update v${status.latest_version}`
                  : 'Nexora Software Update'}
              </h3>
              <p className="text-[11px] text-slate-500">
                Installed: v{status.current_version} ({status.install_kind || 'portable'})
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 space-y-4 text-xs">
          {displayError && (
            <div className="flex items-start gap-2 p-3 rounded-xl bg-rose-500/10 border border-rose-500/30 text-rose-400">
              <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
              <span className="break-all">{displayError}</span>
            </div>
          )}

          {status.update_available ? (
            <>
              <div className="grid grid-cols-2 gap-3 p-3 rounded-xl bg-slate-50 dark:bg-slate-950 border border-slate-200 dark:border-slate-800">
                <div>
                  <span className="block text-[11px] text-slate-500">Release Asset</span>
                  <span className="font-mono font-medium break-all">
                    {status.asset_name || 'GitHub Release Asset'}
                  </span>
                </div>
                <div>
                  <span className="block text-[11px] text-slate-500">Asset Size</span>
                  <span className="font-mono font-medium">
                    {status.asset_size ? formatBytes(status.asset_size) : 'Unknown'}
                  </span>
                </div>
                <div className="col-span-2">
                  <span className="block text-[11px] text-slate-500">
                    {status.verified_sha256 ? 'Verified SHA-256' : 'Expected SHA-256 (SHA256SUMS.txt)'}
                  </span>
                  <span className="font-mono text-[11px] text-emerald-500 dark:text-emerald-400 break-all">
                    {status.verified_sha256 || status.expected_sha256 || 'Fetched & enforced during download'}
                  </span>
                </div>
              </div>

              {status.release_notes && (
                <div>
                  <div className="text-[11px] font-semibold text-slate-500 mb-1.5">
                    Release Notes
                  </div>
                  <pre className="max-h-44 overflow-y-auto whitespace-pre-wrap p-3 rounded-xl bg-slate-50 dark:bg-slate-950 border border-slate-200 dark:border-slate-800 font-sans text-xs text-slate-700 dark:text-slate-300 leading-relaxed">
                    {status.release_notes}
                  </pre>
                </div>
              )}

              {(isDownloading || isVerified || isInstalling) && (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between font-mono text-[11px]">
                    <span className="text-slate-500">
                      {isInstalling
                        ? 'Launching verified installer silently...'
                        : isVerified
                        ? 'SHA-256 verified and ready to install'
                        : 'Downloading verified package...'}
                    </span>
                    <span className="text-cyan-400 font-semibold">
                      {formatBytes(status.downloaded_bytes)}
                      {status.total_bytes > 0 ? ` / ${formatBytes(status.total_bytes)}` : ''} (
                      {status.progress_percent.toFixed(1)}%)
                    </span>
                  </div>
                  <div className="h-2 rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
                    <div
                      className={`h-full transition-all duration-200 ${
                        isVerified || isInstalling ? 'bg-emerald-400' : 'bg-cyan-400'
                      }`}
                      style={{ width: `${Math.min(100, Math.max(0, status.progress_percent))}%` }}
                    />
                  </div>
                </div>
              )}

              {isVerified && isPortable && status.downloaded_path && (
                <div className="flex items-start gap-2 p-3 rounded-xl bg-emerald-500/10 border border-emerald-500/30 text-emerald-400">
                  <CheckCircle2 className="w-4 h-4 shrink-0 mt-0.5" />
                  <div>
                    <div className="font-semibold">Portable archive verified!</div>
                    <div className="font-mono text-[11px] break-all mt-0.5">
                      Saved to: {status.downloaded_path}
                    </div>
                  </div>
                </div>
              )}
            </>
          ) : (
            <div className="flex items-center gap-2.5 p-3 rounded-xl bg-emerald-500/10 border border-emerald-500/25 text-emerald-500 dark:text-emerald-300">
              <CheckCircle2 className="w-4 h-4 shrink-0" />
              <span>
                You are running the latest version (v{status.current_version}).
              </span>
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 px-5 py-3.5 border-t border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950/60 text-xs">
          <div className="flex items-center gap-2">
            {status.release_url && (
              <a
                href={status.release_url}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 hover:bg-slate-200 dark:hover:bg-slate-800"
              >
                <ExternalLink className="w-3.5 h-3.5" /> GitHub Release
              </a>
            )}
            <button
              type="button"
              onClick={handleCheck}
              disabled={busy || isDownloading || isInstalling}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 hover:bg-slate-200 dark:hover:bg-slate-800 disabled:opacity-50"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${busy ? 'animate-spin' : ''}`} /> Re-Check
            </button>
          </div>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 hover:bg-slate-200 dark:hover:bg-slate-800"
            >
              Close
            </button>

            {status.update_available && !isVerified && !isInstalling && (
              <button
                type="button"
                onClick={handleDownload}
                disabled={busy || isDownloading}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold disabled:opacity-50"
              >
                <ArrowDownToLine className="w-3.5 h-3.5" />
                {isDownloading ? 'Downloading...' : 'Download & Verify SHA-256'}
              </button>
            )}

            {status.update_available && isVerified && !isPortable && !isInstalling && (
              <button
                type="button"
                onClick={handleInstall}
                disabled={busy}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-semibold disabled:opacity-50"
              >
                <CheckCircle2 className="w-3.5 h-3.5" /> Install & Restart Now
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
};
