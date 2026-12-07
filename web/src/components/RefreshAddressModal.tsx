import React, { useEffect, useState } from 'react';
import { ExternalLink, RefreshCw, ShieldAlert, X } from 'lucide-react';
import { api } from '../api';
import { Job } from '../types';

interface RefreshAddressModalProps {
  job: Job | null;
  onClose: () => void;
  onRefreshed: () => void;
}

export const RefreshAddressModal: React.FC<RefreshAddressModalProps> = ({
  job,
  onClose,
  onRefreshed,
}) => {
  const [url, setUrl] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (job) {
      setUrl(job.url || '');
      setError(null);
      setSubmitting(false);
    }
  }, [job]);

  if (!job) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = url.trim();
    if (!trimmed) {
      setError('Please enter a refreshed download URL.');
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await api.refreshJob(job.id, trimmed);
      onRefreshed();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to refresh download address.';
      setError(msg);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/75 backdrop-blur-sm p-4">
      <div className="w-full max-w-lg rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 shadow-2xl overflow-hidden">
        <div className="flex items-center justify-between px-5 py-4 border-b border-slate-200 dark:border-slate-800">
          <div className="flex items-center gap-2.5">
            <div className="w-8 h-8 rounded-xl bg-amber-500/15 text-amber-400 flex items-center justify-center">
              <RefreshCw className="w-4 h-4" />
            </div>
            <div>
              <h2 className="text-sm font-semibold">Refresh Expired Download Address</h2>
              <p className="text-xs text-slate-500 truncate max-w-xs">{job.filename}</p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-400 hover:text-slate-200 hover:bg-slate-200 dark:hover:bg-slate-800"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="p-5 space-y-4">
          <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-200/90 space-y-1.5">
            <div className="font-medium text-amber-300">Safe 64 KiB Sample SHA-256 Verification</div>
            <p className="text-slate-300 leading-relaxed">
              The server returned an expired link response (401/403/410). Paste a fresh download URL below.
              Nexora verifies its 64 KiB sample SHA-256 against your local partial file before resuming from the WAL checkpoint.
            </p>
            {job.source_page_url && (
              <a
                href={job.source_page_url}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 text-cyan-400 hover:text-cyan-300 font-medium mt-1"
              >
                <ExternalLink className="w-3.5 h-3.5" />
                Open Source Page to Generate New Link
              </a>
            )}
          </div>

          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-slate-400">New Download URL</label>
            <input
              type="url"
              required
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://..."
              className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 text-xs font-mono focus:outline-none focus:ring-2 focus:ring-amber-500"
            />
          </div>

          {error && (
            <div className="flex items-start gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-300">
              <ShieldAlert className="w-4 h-4 shrink-0 mt-0.5 text-rose-400" />
              <span>{error}</span>
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-2 rounded-xl border border-slate-300 dark:border-slate-700 text-xs font-medium hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-amber-500 hover:bg-amber-400 disabled:opacity-50 text-slate-950 font-semibold text-xs"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${submitting ? 'animate-spin' : ''}`} />
              {submitting ? 'Verifying & Resuming...' : 'Verify & Resume'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
