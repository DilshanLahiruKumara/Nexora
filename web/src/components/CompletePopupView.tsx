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
      <div className="h-screen w-screen bg-[#090D16] text-slate-300 flex items-center justify-center text-xs">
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
      setErrMsg(err instanceof Error ? err.message : 'Action failed');
    }
  };

  const handleCopyFile = async () => {
    setErrMsg('');
    try {
      await api.copyJobFile(job.id);
      setCopiedFile(true);
      window.setTimeout(() => setCopiedFile(false), 2600);
    } catch (err) {
      setErrMsg(err instanceof Error ? err.message : 'Failed to copy file');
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
    <div className="h-screen w-screen overflow-y-auto bg-[#090D16] text-slate-100 flex flex-col justify-between p-4 select-none">
      <div className="space-y-3 min-h-0">
        {/* Completion Hero Header */}
        <div className="flex items-start justify-between gap-3 p-3 rounded-xl bg-gradient-to-r from-emerald-500/15 via-cyan-500/10 to-slate-900 border border-emerald-500/35">
          <div className="flex items-center gap-3 min-w-0">
            <div className="relative w-10 h-10 rounded-xl bg-emerald-500/15 border border-emerald-400/35 flex items-center justify-center shrink-0">
              <FileTypeIcon filename={job.filename} className="w-5 h-5" />
              <CheckCircle2 className="w-4 h-4 text-emerald-400 bg-[#090D16] rounded-full absolute -bottom-1 -right-1" />
            </div>
            <div className="min-w-0">
              <div className="text-[11px] font-bold uppercase tracking-wider text-emerald-400">
                Download Complete
              </div>
              <div className="text-sm font-semibold truncate" title={job.filename}>
                {job.filename}
              </div>
              <div className="flex flex-wrap items-center gap-1.5 mt-1 text-[11px] text-slate-300 font-mono">
                <span>
                  {formatBytes(job.total_size)} ({job.total_size.toLocaleString()} bytes)
                </span>
                {durationSec > 0 && (
                  <span className="text-cyan-300">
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
              className="inline-flex items-center gap-1 px-2 py-1 rounded-full bg-emerald-500/15 border border-emerald-500/35 text-emerald-300 text-[10px] font-semibold shrink-0 hover:bg-emerald-500/25"
            >
              {copiedSha ? <Check className="w-3 h-3" /> : <ShieldCheck className="w-3 h-3" />}
              {copiedSha ? 'SHA Copied' : 'SHA-256'}
            </button>
          )}
        </div>

        {/* Copyable Address & Saved Location */}
        <div className="space-y-2 text-[11px]">
          <div className="p-2 rounded-lg bg-slate-900/90 border border-slate-800 flex items-center justify-between gap-2">
            <span className="text-slate-400 shrink-0 w-16">Address</span>
            <span className="font-mono text-slate-300 truncate flex-1 select-text" title={job.url}>
              {job.url}
            </span>
          </div>
          <div className="p-2 rounded-lg bg-slate-900/90 border border-slate-800 flex items-center justify-between gap-2">
            <span className="text-slate-400 shrink-0 w-16">Saved As</span>
            <span className="font-mono text-slate-200 truncate flex-1 select-text" title={job.final_path}>
              {job.final_path}
            </span>
          </div>
        </div>

        {errMsg && (
          <div className="px-2.5 py-1.5 rounded-lg bg-rose-500/15 border border-rose-500/30 text-rose-300 text-xs">
            {errMsg}
          </div>
        )}
      </div>

      {/* Action Buttons + Preference */}
      <div className="space-y-2.5 pt-2 border-t border-slate-800/80 text-xs">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => runAction(() => api.openJobFile(job.id))}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-gradient-to-r from-cyan-500 to-emerald-400 hover:brightness-110 text-slate-950 font-bold"
          >
            <ExternalLink className="w-3.5 h-3.5" /> Open
          </button>
          <button
            type="button"
            onClick={() => runAction(() => api.openJobWith(job.id))}
            className="px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-200 font-medium"
          >
            Open With...
          </button>
          <button
            type="button"
            onClick={() => runAction(() => api.openJobFolder(job.id))}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-200 font-medium"
          >
            <FolderOpen className="w-3.5 h-3.5 text-cyan-400" /> Show in Folder
          </button>
          <button
            type="button"
            onClick={handleCopyFile}
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border font-medium transition ${
              copiedFile
                ? 'bg-emerald-500/20 border-emerald-500/40 text-emerald-300'
                : 'bg-slate-800 border-slate-700 hover:bg-slate-700 text-slate-200'
            }`}
          >
            {copiedFile ? <Check className="w-3.5 h-3.5" /> : <ClipboardCopy className="w-3.5 h-3.5 text-cyan-400" />}
            {copiedFile ? 'Copied! Paste with Ctrl+V' : 'Copy File'}
          </button>
          <button
            type="button"
            onClick={() => nativeCloseWindow()}
            className="ml-auto inline-flex items-center gap-1 px-3 py-1.5 rounded-xl border border-slate-700 hover:bg-slate-800 text-slate-300"
          >
            <X className="w-3.5 h-3.5" /> Close
          </button>
        </div>

        <label className="inline-flex items-center gap-2 text-[11px] text-slate-400 cursor-pointer">
          <input
            type="checkbox"
            checked={dontShowAgain}
            onChange={(e) => handleDontShowToggle(e.target.checked)}
            className="accent-cyan-500"
          />
          Don&apos;t show this dialog again
        </label>
      </div>
    </div>
  );
};
