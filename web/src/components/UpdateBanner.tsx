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
    <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 rounded-xl border border-accent/30 text-xs bg-surface">
      <div className="flex items-center gap-2.5 min-w-0">
        <Sparkles className="w-4 h-4 text-accent shrink-0" />
        <div className="truncate">
          <span className="font-semibold text-accent">
            Nexora v{status.latest_version} is available
          </span>
          <span className="text-fg2 ml-2">
            (current v{status.current_version} • SHA-256 verified update)
          </span>
        </div>
      </div>
      <div className="flex items-center gap-2 shrink-0">
        {status.state === 'downloading' && (
          <span className="font-mono text-accent">
            {status.progress_percent.toFixed(0)}%
          </span>
        )}
        <button
          type="button"
          onClick={onOpenModal}
          className="px-3 py-1 rounded-lg bg-accent hover:bg-accent/90 text-white font-semibold transition"
        >
          {status.state === 'verified' ? 'Install Update' : 'Review & Update'}
        </button>
        <button
          type="button"
          onClick={onDismiss}
          title="Dismiss update banner"
          className="p-1 rounded-lg text-fg3 hover:text-fg hover:bg-hover"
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
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div className="w-full max-w-xl rounded-2xl border border-line bg-surface shadow-dialog overflow-hidden">
        <div className="flex items-center justify-between px-5 py-4 border-b border-line">
          <div className="flex items-center gap-2.5">
            <ShieldCheck className="w-5 h-5 text-accent" />
            <div>
              <h3 className="text-sm font-bold">
                {status.update_available
                  ? `Nexora Update v${status.latest_version}`
                  : 'Nexora Software Update'}
              </h3>
              <p className="text-[11px] text-fg3">
                Installed: v{status.current_version} ({status.install_kind || 'portable'})
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-fg3 hover:bg-hover"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 space-y-4 text-xs">
          {displayError && (
            <div className="flex items-start gap-2 p-3 rounded-xl bg-bad/10 border border-bad/30 text-bad">
              <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
              <span className="break-all">{displayError}</span>
            </div>
          )}

          {status.update_available ? (
            <>
              <div className="grid grid-cols-2 gap-3 p-3 rounded-xl bg-surface border border-line">
                <div>
                  <span className="block text-[11px] text-fg3">Release Asset</span>
                  <span className="font-mono font-medium break-all">
                    {status.asset_name || 'GitHub Release Asset'}
                  </span>
                </div>
                <div>
                  <span className="block text-[11px] text-fg3">Asset Size</span>
                  <span className="font-mono font-medium">
                    {status.asset_size ? formatBytes(status.asset_size) : 'Unknown'}
                  </span>
                </div>
                <div className="col-span-2">
                  <span className="block text-[11px] text-fg3">
                    {status.verified_sha256 ? 'Verified SHA-256' : 'Expected SHA-256 (SHA256SUMS.txt)'}
                  </span>
                  <span className="font-mono text-[11px] text-ok break-all">
                    {status.verified_sha256 || status.expected_sha256 || 'Fetched & enforced during download'}
                  </span>
                </div>
              </div>

              {status.release_notes && (
                <div>
                  <div className="text-[11px] font-semibold text-fg3 mb-1.5">
                    Release Notes
                  </div>
                  <pre className="max-h-44 overflow-y-auto whitespace-pre-wrap p-3 rounded-xl bg-surface border border-line font-sans text-xs text-fg2 leading-relaxed">
                    {status.release_notes}
                  </pre>
                </div>
              )}

              {(isDownloading || isVerified || isInstalling) && (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between font-mono text-[11px]">
                    <span className="text-fg3">
                      {isInstalling
                        ? 'Launching verified installer silently...'
                        : isVerified
                        ? 'SHA-256 verified and ready to install'
                        : 'Downloading verified package...'}
                    </span>
                    <span className="text-accent font-semibold">
                      {formatBytes(status.downloaded_bytes)}
                      {status.total_bytes > 0 ? ` / ${formatBytes(status.total_bytes)}` : ''} (
                      {status.progress_percent.toFixed(1)}%)
                    </span>
                  </div>
                  <div className="h-2 rounded-full bg-hover overflow-hidden">
                    <div
                      className={`h-full transition-all duration-200 ${
                        isVerified || isInstalling ? 'bg-ok' : 'bg-accent'
                      }`}
                      style={{ width: `${Math.min(100, Math.max(0, status.progress_percent))}%` }}
                    />
                  </div>
                </div>
              )}

              {isVerified && isPortable && status.downloaded_path && (
                <div className="flex items-start gap-2 p-3 rounded-xl bg-ok/10 border border-ok/30 text-ok">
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
            <div className="flex items-center gap-2.5 p-3 rounded-xl bg-ok/10 border border-ok/30 text-ok">
              <CheckCircle2 className="w-4 h-4 shrink-0" />
              <span>
                You are running the latest version (v{status.current_version}).
              </span>
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 px-5 py-3.5 border-t border-line bg-surface text-xs">
          <div className="flex items-center gap-2">
            {status.release_url && (
              <a
                href={status.release_url}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-line hover:bg-hover"
              >
                <ExternalLink className="w-3.5 h-3.5" /> GitHub Release
              </a>
            )}
            <button
              type="button"
              onClick={handleCheck}
              disabled={busy || isDownloading || isInstalling}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-line hover:bg-hover disabled:opacity-50"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${busy ? 'animate-spin' : ''}`} /> Re-Check
            </button>
          </div>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="px-3 py-1.5 rounded-lg border border-line hover:bg-hover"
            >
              Close
            </button>

            {status.update_available && !isVerified && !isInstalling && (
              <button
                type="button"
                onClick={handleDownload}
                disabled={busy || isDownloading}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-accent hover:bg-accent/90 text-white font-semibold disabled:opacity-50"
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
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-ok hover:bg-ok text-white font-semibold disabled:opacity-50"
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
