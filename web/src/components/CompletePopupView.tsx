import { displayAddress } from '../downloadHelpers';
import React, { useEffect, useState } from 'react';
import {
  Check,
  CheckCircle2,
  ClipboardCopy,
  ExternalLink,
  FolderOpen,
  ShieldCheck,
  X,
} from 'lucide-react';
import { api } from '../api';
import { formatFileActionError } from '../downloadHelpers';
import { formatBytes, formatETA, formatSpeed } from '../format';
import { nativeCloseWindow, nativeSetTitle } from '../native';
import { Job, Settings } from '../types';
import { FileTypeIcon } from './CapturePopupView';

interface Props {
  job: Job | null;
  settings: Settings | null;
  onSettingsUpdated: (next: Settings) => void;
  acknowledgeTransfer?: boolean;
}

export const CompletePopupView: React.FC<Props> = ({
  job,
  settings,
  onSettingsUpdated,
  acknowledgeTransfer,
}) => {
  const [copiedFile, setCopiedFile] = useState(false);
  const [copiedSha, setCopiedSha] = useState(false);
  const [dontShowAgain, setDontShowAgain] = useState(false);
  const [errMsg, setErrMsg] = useState('');

  useEffect(() => {
    if (acknowledgeTransfer && job?.id) {
      api.completionDisplayed(job.id).catch(() => {});
    }
  }, [acknowledgeTransfer, job?.id]);

  useEffect(() => {
    if (job?.filename) {
      nativeSetTitle(`Complete • ${job.filename} — Nexora`);
    } else {
      nativeSetTitle('Download Complete — Nexora');
    }
  }, [job?.filename]);

  if (!job) {
    return (
      <div className="h-screen w-screen bg-canvas text-fg2 flex items-center justify-center text-xs">
        Loading completed download...
      </div>
    );
  }

  const durationSec =
    job.completed_at && job.created_at && job.completed_at > job.created_at
      ? job.completed_at - job.created_at
      : 0;
  const avgSpeed = durationSec > 0 && job.total_size > 0 ? job.total_size / durationSec : 0;

  const runAction = async (fn: () => Promise<unknown>) => {
    setErrMsg('');
    try {
      await fn();
    } catch (err) {
      setErrMsg(formatFileActionError(err));
    }
  };

  const handleCopyFile = async () => {
    setErrMsg('');
    try {
      await api.copyJobFile(job.id);
      setCopiedFile(true);
      window.setTimeout(() => setCopiedFile(false), 2600);
    } catch (err) {
      setErrMsg(formatFileActionError(err));
    }
  };

  const handleDontShowToggle = async (checked: boolean) => {
    setDontShowAgain(checked);
    if (!settings) return;
    try {
      const updated = await api.saveSettings({
        ...settings,
        show_complete_popup: !checked,
      });
      onSettingsUpdated(updated);
    } catch {
      // ignore
    }
  };

  return (
    <div className="h-screen w-screen overflow-y-auto bg-canvas text-fg flex flex-col justify-between p-4 select-none">
      <div className="space-y-3 min-h-0">
        {/* Completion Hero Header */}
        <div className="flex items-start justify-between gap-3 p-3 rounded-xl border border-ok/30 bg-surface">
          <div className="flex items-center gap-3 min-w-0">
            <div className="relative w-10 h-10 rounded-xl bg-ok/10 border border-ok/30 flex items-center justify-center shrink-0">
              <FileTypeIcon filename={job.filename} className="w-5 h-5" />
              <CheckCircle2 className="w-4 h-4 text-ok bg-canvas rounded absolute -bottom-1 -right-1" />
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 text-[11px] text-fg3">
                <span className="h-1.5 w-1.5 rounded-full bg-dot-done" />
                Completed
              </div>
              <div className="text-sm font-semibold truncate" title={job.filename}>
                {job.filename}
              </div>
              <div className="flex flex-wrap items-center gap-1.5 mt-1 text-[11px] text-fg2 font-mono">
                <span>
                  {formatBytes(job.total_size)} ({job.total_size.toLocaleString()} bytes)
                </span>
                {durationSec > 0 && (
                  <span className="text-accent">
                    &bull; Avg {formatSpeed(avgSpeed)} ({formatETA(durationSec)})
                  </span>
                )}
              </div>
            </div>
          </div>

          {job.sha256 && (
            <button
              type="button"
              onClick={() => {
                navigator.clipboard?.writeText(job.sha256 || '');
                setCopiedSha(true);
                window.setTimeout(() => setCopiedSha(false), 1800);
              }}
              title={`Click to copy SHA-256:\n${job.sha256}`}
              className="inline-flex items-center gap-1 px-2 py-1 rounded bg-ok/10 border border-ok/30 text-ok text-[10px] font-semibold shrink-0 hover:bg-ok/10"
            >
              {copiedSha ? <Check className="w-3 h-3" /> : <ShieldCheck className="w-3 h-3" />}
              {copiedSha ? 'SHA Copied' : 'SHA-256'}
            </button>
          )}
        </div>

        {/* Copyable Address & Saved Location */}
        <div className="space-y-2 text-[11px]">
          <div className="p-2 rounded-lg bg-surface border border-line flex items-center justify-between gap-2">
            <span className="text-fg3 shrink-0 w-16">Address</span>
            <span className="font-mono text-fg2 truncate flex-1 select-text" title={displayAddress(job.url)}>
              {displayAddress(job.url)}
            </span>
          </div>
          <div className="p-2 rounded-lg bg-surface border border-line flex items-center justify-between gap-2">
            <span className="text-fg3 shrink-0 w-16">Saved As</span>
            <span className="font-mono text-fg truncate flex-1 select-text" title={job.final_path}>
              {job.final_path}
            </span>
          </div>
        </div>

        {errMsg && (
          <div role="alert" className="px-2.5 py-1.5 rounded-lg bg-bad/10 border border-bad/30 text-bad text-xs">
            {errMsg}
          </div>
        )}
      </div>

      {/* Action Buttons + Preference */}
      <div className="space-y-2.5 pt-2 border-t border-line text-xs">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => runAction(() => api.openJobFile(job.id))}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded text-white font-medium bg-accent hover:bg-accent/90"
          >
            <ExternalLink className="w-3.5 h-3.5" /> Open
          </button>
          <button
            type="button"
            onClick={() => runAction(() => api.openJobWith(job.id))}
            className="px-3 py-1.5 rounded-xl bg-hover hover:bg-line text-fg font-medium"
          >
            Open With...
          </button>
          <button
            type="button"
            onClick={() => runAction(() => api.openJobFolder(job.id))}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-hover hover:bg-line text-fg font-medium"
          >
            <FolderOpen className="w-3.5 h-3.5 text-accent" /> Show in Folder
          </button>
          <button
            type="button"
            onClick={handleCopyFile}
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border font-medium transition ${
              copiedFile
                ? 'bg-ok/10 border-ok/30 text-ok'
                : 'bg-hover border-line hover:bg-hover text-fg'
            }`}
          >
            {copiedFile ? <Check className="w-3.5 h-3.5" /> : <ClipboardCopy className="w-3.5 h-3.5 text-accent" />}
            {copiedFile ? 'Copied! Paste with Ctrl+V' : 'Copy File'}
          </button>
          <button
            type="button"
            onClick={() => nativeCloseWindow()}
            className="ml-auto inline-flex items-center gap-1 px-3 py-1.5 rounded-xl border border-line hover:bg-hover text-fg2"
          >
            <X className="w-3.5 h-3.5" /> Close
          </button>
        </div>

        <label className="inline-flex items-center gap-2 text-[11px] text-fg3 cursor-pointer">
          <input
            type="checkbox"
            checked={dontShowAgain}
            onChange={(e) => handleDontShowToggle(e.target.checked)}
            className="accent-accent"
          />
          Don&apos;t show this dialog again
        </label>
      </div>
    </div>
  );
};
