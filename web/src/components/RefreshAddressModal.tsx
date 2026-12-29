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
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div className="w-full max-w-lg rounded-2xl border border-line bg-surface shadow-dialog overflow-hidden">
        <div className="flex items-center justify-between px-5 py-4 border-b border-line">
          <div className="flex items-center gap-2.5">
            <div className="w-8 h-8 rounded-xl bg-warn/10 text-warn flex items-center justify-center">
              <RefreshCw className="w-4 h-4" />
            </div>
            <div>
              <h2 className="text-sm font-semibold">Refresh Expired Download Address</h2>
              <p className="text-xs text-fg3 truncate max-w-xs">{job.filename}</p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-fg3 hover:text-fg hover:bg-hover"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="p-5 space-y-4">
          <div className="rounded-xl border border-warn/30 bg-warn/10 p-3 text-xs text-warn/90 space-y-1.5">
            <div className="font-medium text-warn">Safe 64 KB Sample SHA-256 Verification</div>
            <p className="text-fg2 leading-relaxed">
              The server returned an expired link response (401/403/410). Paste a fresh download URL below.
              Nexora verifies its 64 KB sample SHA-256 against your local partial file before resuming.
            </p>
            {job.source_page_url && (
              <a
                href={job.source_page_url}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1.5 text-accent hover:text-accent font-medium mt-1"
              >
                <ExternalLink className="w-3.5 h-3.5" />
                Open Source Page to Generate New Link
              </a>
            )}
          </div>

          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-fg3">New Download URL</label>
            <input
              type="url"
              required
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://..."
              className="w-full px-3 py-2 rounded-xl border border-line bg-surface text-xs font-mono focus:outline-none focus:ring-2 focus:ring-warn"
            />
          </div>

          {error && (
            <div className="flex items-start gap-2 rounded-xl border border-bad/30 bg-bad/10 p-3 text-xs text-bad">
              <ShieldAlert className="w-4 h-4 shrink-0 mt-0.5 text-bad" />
              <span>{error}</span>
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-2 rounded-xl border border-line text-xs font-medium hover:bg-hover"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-warn hover:bg-warn disabled:opacity-50 text-fg font-semibold text-xs"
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
