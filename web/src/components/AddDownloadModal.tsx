import React, { useEffect, useState } from 'react';
import { CheckCircle2, ShieldAlert, Sparkles, X, Loader2 } from 'lucide-react';
import { api } from '../api';
import { formatBytes, unitLabel } from '../format';
import { BudgetMode, PreflightResponse, Recipe } from '../types';

interface Props {
  open: boolean;
  recipes: Recipe[];
  defaultDir: string;
  onClose: () => void;
  onAdded: () => void;
}

export const AddDownloadModal: React.FC<Props> = ({ open, recipes, defaultDir, onClose, onAdded }) => {
  const [url, setUrl] = useState('');
  const [filename, setFilename] = useState('');
  const [saveDir, setSaveDir] = useState('');
  const [category, setCategory] = useState('');
  const [recipeId, setRecipeId] = useState('max-speed');
  const [budgetMode, setBudgetMode] = useState<BudgetMode>('full_aggregate');
  const [capMiB, setCapMiB] = useState(200);
  const [preflight, setPreflight] = useState<PreflightResponse | null>(null);
  const [probing, setProbing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errMsg, setErrMsg] = useState('');

  useEffect(() => {
    if (!open) return;
    setErrMsg('');
  }, [open]);

  useEffect(() => {
    const r = recipes.find((x) => x.id === recipeId);
    if (r) {
      setBudgetMode(r.budget_mode);
      if (r.metered_cap_bytes > 0) {
        setCapMiB(Math.round(r.metered_cap_bytes / (1024 * 1024)));
      }
    }
  }, [recipeId, recipes]);

  useEffect(() => {
    const trimmed = url.trim();
    if (!open || (!trimmed.startsWith('http://') && !trimmed.startsWith('https://'))) {
      setPreflight(null);
      return;
    }
    const timer = window.setTimeout(async () => {
      setProbing(true);
      setErrMsg('');
      try {
        const res = await api.preflight(trimmed);
        setPreflight(res);
        if (!filename) setFilename(res.report.filename);
        setCategory(res.category);
      } catch (e) {
        setPreflight(null);
        setErrMsg(e instanceof Error ? e.message : 'Preflight failed');
      } finally {
        setProbing(false);
      }
    }, 450);
    return () => window.clearTimeout(timer);
  }, [url, open]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!url.trim()) return;
    setSubmitting(true);
    setErrMsg('');
    try {
      await api.addJob({
        url: url.trim(),
        filename: filename.trim() || undefined,
        save_dir: saveDir.trim() || undefined,
        category: category || undefined,
        recipe_id: recipeId || undefined,
        budget_mode: budgetMode,
        metered_cap_bytes: budgetMode === 'tail_rescue' ? capMiB * 1024 * 1024 : 0,
        reliability_score: preflight?.report.score ?? 0,
        reliability_grade: preflight?.report.grade ?? '',
        total_size: preflight?.report.total_size ?? 0,
      });
      setUrl('');
      setFilename('');
      setPreflight(null);
      onAdded();
      onClose();
    } catch (e) {
      setErrMsg(e instanceof Error ? e.message : 'Failed to queue download');
    } finally {
      setSubmitting(false);
    }
  };

  const score = preflight?.report.score ?? 0;
  const scoreColor =
    score >= 85
      ? 'text-ok bg-ok/10 border-ok/30'
      : score >= 60
      ? 'text-warn bg-warn/10 border-warn/30'
      : 'text-bad bg-bad/10 border-bad/30';

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div className="w-full max-w-2xl rounded-2xl border border-line bg-surface shadow-dialog overflow-hidden">
        <div className="flex items-center justify-between px-6 py-4 border-b border-line">
          <div className="flex items-center gap-2">
            <Sparkles className="w-5 h-5 text-accent" />
            <h2 className="text-lg font-semibold">Add Download</h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-fg3 hover:text-fg hover:bg-hover"
          >
            <X className="w-5 h-5" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="p-6 space-y-4 max-h-[82vh] overflow-y-auto">
          <div>
            <label className="block text-xs font-medium text-fg3 mb-1.5">
              Download URL
            </label>
            <div className="relative">
              <input
                type="url"
                required
                autoFocus
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="https://example.com/large-file.iso"
                className="w-full px-3.5 py-2.5 rounded-xl border border-line bg-surface text-sm focus:outline-none focus:ring-2 focus:ring-accent"
              />
              {probing && (
                <Loader2 className="w-4 h-4 text-accent animate-spin absolute right-3 top-3" />
              )}
            </div>
          </div>

          {preflight && (
            <div className="rounded-xl border border-line bg-surface p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="text-sm font-semibold">{preflight.report.filename}</div>
                  <div className="text-xs text-fg3">
                    Size: {formatBytes(preflight.report.total_size)} &bull; Category: {preflight.category}
                  </div>
                </div>
                <div className={`px-3 py-1 rounded border text-xs font-semibold ${scoreColor}`}>
                  Resume Support: {preflight.report.score}/100 ({preflight.report.grade})
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5 text-xs">
                {preflight.report.checks.map((chk) => (
                  <div key={chk.name} className="flex items-start gap-1.5 text-fg2">
                    {chk.passed ? (
                      <CheckCircle2 className="w-3.5 h-3.5 text-ok shrink-0 mt-0.5" />
                    ) : (
                      <ShieldAlert className="w-3.5 h-3.5 text-warn shrink-0 mt-0.5" />
                    )}
                    <span>
                      <strong className="font-medium">{chk.name}:</strong> {chk.points}/{chk.max}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label className="block text-xs font-medium text-fg3 mb-1.5">
                Filename (optional)
              </label>
              <input
                type="text"
                value={filename}
                onChange={(e) => setFilename(e.target.value)}
                placeholder="Auto-detected"
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface text-sm"
              />
            </div>
            <div>
              <label className="block text-xs font-medium text-fg3 mb-1.5">
                Download Preset
              </label>
              <select
                value={recipeId}
                onChange={(e) => setRecipeId(e.target.value)}
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface text-sm"
              >
                {recipes.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label className="block text-xs font-medium text-fg3 mb-1.5">
                Metered Data Use
              </label>
              <select
                value={budgetMode}
                onChange={(e) => setBudgetMode(e.target.value as BudgetMode)}
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface text-sm"
              >
                <option value="full_aggregate">Full Aggregate (All Active NICs)</option>
                <option value="tail_rescue">Tail Rescue (Metered only for final 5% / stalls)</option>
                <option value="primary_only">Primary Only (Unlimited NICs exclusively)</option>
              </select>
            </div>

            {budgetMode === 'tail_rescue' ? (
              <div>
                <label className="block text-xs font-medium text-fg3 mb-1.5">
                  Metered Rescue Cap ({unitLabel('MB')})
                </label>
                <input
                  type="number"
                  min={10}
                  max={10240}
                  value={capMiB}
                  onChange={(e) => setCapMiB(Number(e.target.value) || 200)}
                  className="w-full px-3 py-2 rounded-xl border border-line bg-surface text-sm"
                />
              </div>
            ) : (
              <div>
                <label className="block text-xs font-medium text-fg3 mb-1.5">
                  Save Folder (blank = Auto-Categorize)
                </label>
                <input
                  type="text"
                  value={saveDir}
                  onChange={(e) => setSaveDir(e.target.value)}
                  placeholder={`${defaultDir}\\${category || 'Other'}`}
                  className="w-full px-3 py-2 rounded-xl border border-line bg-surface text-sm"
                />
              </div>
            )}
          </div>

          {errMsg && (
            <div className="text-xs text-bad bg-bad/10 border border-bad/30 rounded-xl px-3 py-2">
              {errMsg}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-2 rounded-xl text-sm font-medium text-fg3 hover:text-fg hover:bg-hover"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={submitting || !url.trim()}
              className="px-5 py-2 rounded-xl text-sm font-semibold bg-accent hover:bg-accent/90 text-white disabled:opacity-50"
            >
              {submitting ? 'Adding...' : 'Start Download'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
