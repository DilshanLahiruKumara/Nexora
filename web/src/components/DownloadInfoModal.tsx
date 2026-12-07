import React, { useEffect, useState } from 'react';
import { Clock, FileArchive, Loader2, Plus, ShieldCheck, Sparkles, X } from 'lucide-react';
import { api } from '../api';
import { formatBytes } from '../format';
import {
  BudgetMode,
  CategoryRule,
  DownloadQueue,
  PendingConfirmation,
  PreflightResponse,
  Recipe,
} from '../types';

interface Props {
  open: boolean;
  pending?: PendingConfirmation | null;
  recipes: Recipe[];
  categories: CategoryRule[];
  queues: DownloadQueue[];
  defaultDir: string;
  onClose: () => void;
  onAdded: () => void;
  onCategoriesChanged: () => void;
}

export const DownloadInfoModal: React.FC<Props> = ({
  open,
  pending,
  recipes,
  categories,
  queues,
  defaultDir,
  onClose,
  onAdded,
  onCategoriesChanged,
}) => {
  const [url, setUrl] = useState('');
  const [filename, setFilename] = useState('');
  const [category, setCategory] = useState('Other');
  const [saveDir, setSaveDir] = useState('');
  const [rememberPath, setRememberPath] = useState(false);
  const [queueId, setQueueId] = useState('main');
  const [recipeId, setRecipeId] = useState('max-speed');
  const [budgetMode, setBudgetMode] = useState<BudgetMode>('full_aggregate');
  const [capMiB, setCapMiB] = useState(200);
  const [description, setDescription] = useState('');
  const [useChromeTLS, setUseChromeTLS] = useState(false);
  const [preflight, setPreflight] = useState<PreflightResponse | null>(null);
  const [probing, setProbing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errMsg, setErrMsg] = useState('');

  const [newCatOpen, setNewCatOpen] = useState(false);
  const [newCatName, setNewCatName] = useState('');

  useEffect(() => {
    if (!open) return;
    setErrMsg('');
    if (pending) {
      setUrl(pending.request.url);
      setFilename(pending.suggested_name || pending.request.filename || '');
      setCategory(pending.suggested_category || 'Other');
      setSaveDir('');
      setDescription(pending.request.source_page_url || '');
    } else {
      setUrl('');
      setFilename('');
      setCategory('');
      setSaveDir('');
      setDescription('');
      setPreflight(null);
    }
  }, [open, pending]);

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
        if (!category) setCategory(res.category);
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

  const submitDownload = async (startPaused: boolean) => {
    if (!url.trim()) return;
    setSubmitting(true);
    setErrMsg('');
    const payload = {
      url: url.trim(),
      filename: filename.trim() || undefined,
      save_dir: saveDir.trim() || undefined,
      category: category || undefined,
      remember_category_path: rememberPath,
      queue_id: queueId || 'main',
      recipe_id: recipeId || undefined,
      description: description.trim() || undefined,
      budget_mode: budgetMode,
      metered_cap_bytes: budgetMode === 'tail_rescue' ? capMiB * 1024 * 1024 : 0,
      use_chrome_tls: useChromeTLS,
      start_paused: startPaused,
      reliability_score: preflight?.report.score ?? pending?.reliability_score ?? 0,
      reliability_grade: preflight?.report.grade ?? pending?.reliability_grade ?? '',
      total_size: preflight?.report.total_size ?? pending?.estimated_size ?? 0,
    };

    try {
      if (pending) {
        await api.confirmPending(pending.id, payload);
      } else {
        await api.addJob(payload);
      }
      onAdded();
      onClose();
    } catch (e) {
      setErrMsg(e instanceof Error ? e.message : 'Failed to queue download');
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async () => {
    if (pending) {
      await api.dismissPending(pending.id).catch(() => {});
    }
    onClose();
  };

  const handleQuickCreateCategory = async () => {
    const clean = newCatName.trim();
    if (!clean) return;
    const saved = await api.saveCategory({
      id: clean.toLowerCase().replace(/\s+/g, '-'),
      name: clean,
      builtin: false,
      extensions: [],
    });
    setCategory(saved.name);
    setNewCatName('');
    setNewCatOpen(false);
    onCategoriesChanged();
  };

  const displaySize = preflight?.report.total_size ?? pending?.estimated_size ?? 0;
  const score = preflight?.report.score ?? pending?.reliability_score ?? 0;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/75 backdrop-blur-sm p-4">
      <div className="w-full max-w-2xl rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 shadow-2xl overflow-hidden">
        <div className="flex items-center justify-between px-6 py-4 border-b border-slate-200 dark:border-slate-800">
          <div className="flex items-center gap-2.5">
            <Sparkles className="w-5 h-5 text-cyan-400" />
            <div>
              <h2 className="text-base font-semibold">
                {pending ? 'Download File Info (Browser Hand-off)' : 'Download File Info'}
              </h2>
              <p className="text-[11px] text-slate-500">
                Multi-interface segmentation with Boost Budget &amp; crash-safe WAL persistence
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={handleCancel}
            className="p-1.5 rounded-lg text-slate-400 hover:text-slate-200 hover:bg-slate-800/50"
          >
            <X className="w-5 h-5" />
          </button>
        </div>

        <div className="p-6 space-y-4 max-h-[80vh] overflow-y-auto text-xs">
          <div>
            <label className="block font-medium text-slate-500 dark:text-slate-400 mb-1">URL</label>
            <div className="relative">
              <input
                type="url"
                required
                autoFocus={!pending}
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="https://example.com/archive.iso"
                className="w-full px-3.5 py-2.5 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 text-sm focus:outline-none focus:ring-2 focus:ring-cyan-500"
              />
              {probing && <Loader2 className="w-4 h-4 text-cyan-400 animate-spin absolute right-3 top-3" />}
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-950/70 p-3">
            <div className="flex items-center gap-2.5">
              <FileArchive className="w-6 h-6 text-cyan-400" />
              <div>
                <div className="font-semibold text-sm">{filename || 'Pending URL resolution'}</div>
                <div className="text-slate-500">
                  Estimated Size: <span className="font-mono text-slate-300">{displaySize > 0 ? formatBytes(displaySize) : 'Detecting...'}</span>
                </div>
              </div>
            </div>
            {score > 0 && (
              <span className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-emerald-500/15 text-emerald-400 border border-emerald-500/30 font-medium">
                <ShieldCheck className="w-3.5 h-3.5" />
                Reliability {score}/100 ({preflight?.report.grade || pending?.reliability_grade})
              </span>
            )}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="block font-medium text-slate-400">Category</label>
              <div className="flex gap-1.5">
                <select
                  value={category}
                  onChange={(e) => setCategory(e.target.value)}
                  className="flex-1 px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
                >
                  {categories.map((c) => (
                    <option key={c.id} value={c.name}>
                      {c.name}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  title="New Category"
                  onClick={() => setNewCatOpen((v) => !v)}
                  className="px-2.5 py-2 rounded-xl border border-slate-300 dark:border-slate-700 hover:bg-slate-800"
                >
                  <Plus className="w-4 h-4" />
                </button>
              </div>
              {newCatOpen && (
                <div className="flex gap-1.5 pt-1">
                  <input
                    type="text"
                    value={newCatName}
                    onChange={(e) => setNewCatName(e.target.value)}
                    placeholder="Category name"
                    className="flex-1 px-2.5 py-1.5 rounded-lg border border-slate-700 bg-slate-950"
                  />
                  <button
                    type="button"
                    onClick={handleQuickCreateCategory}
                    className="px-2.5 py-1.5 rounded-lg bg-cyan-500 text-slate-950 font-semibold"
                  >
                    Add
                  </button>
                </div>
              )}
            </div>

            <div className="space-y-1">
              <label className="block font-medium text-slate-400">Filename Override</label>
              <input
                type="text"
                value={filename}
                onChange={(e) => setFilename(e.target.value)}
                placeholder="Auto-detected from server"
                className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
              />
            </div>

            <div className="space-y-1 sm:col-span-2">
              <label className="block font-medium text-slate-400">Save As Directory</label>
              <input
                type="text"
                value={saveDir}
                onChange={(e) => setSaveDir(e.target.value)}
                placeholder={defaultDir ? `${defaultDir}\\${category || 'Other'}` : 'Default category folder'}
                className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 font-mono"
              />
              <label className="inline-flex items-center gap-2 pt-1 cursor-pointer text-slate-400">
                <input
                  type="checkbox"
                  checked={rememberPath}
                  onChange={(e) => setRememberPath(e.target.checked)}
                  className="rounded border-slate-600 text-cyan-500"
                />
                Remember this path for category &ldquo;{category || 'Other'}&rdquo;
              </label>
            </div>

            <div className="space-y-1">
              <label className="block font-medium text-slate-400">Target Queue</label>
              <select
                value={queueId}
                onChange={(e) => setQueueId(e.target.value)}
                className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
              >
                {queues.map((q) => (
                  <option key={q.id} value={q.id}>
                    {q.name}
                  </option>
                ))}
              </select>
            </div>

            <div className="space-y-1">
              <label className="block font-medium text-slate-400">Recipe / Boost Budget</label>
              <select
                value={recipeId}
                onChange={(e) => setRecipeId(e.target.value)}
                className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
              >
                {recipes.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name} ({r.budget_mode})
                  </option>
                ))}
              </select>
            </div>

            <div className="space-y-1 sm:col-span-2">
              <label className="block font-medium text-slate-400">Description / Source Note</label>
              <input
                type="text"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Optional note"
                className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
              />
            </div>

            <label className="inline-flex items-center gap-2 cursor-pointer sm:col-span-2 text-slate-400">
              <input
                type="checkbox"
                checked={useChromeTLS}
                onChange={(e) => setUseChromeTLS(e.target.checked)}
                className="rounded border-slate-600 text-cyan-500"
              />
              Use Chrome TLS Fingerprint (uTLS HTTP/1.1) for strict CDNs
            </label>
          </div>

          {errMsg && (
            <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 p-3 text-rose-300">
              {errMsg}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 pt-3 border-t border-slate-200 dark:border-slate-800">
            <button
              type="button"
              onClick={handleCancel}
              className="px-4 py-2 rounded-xl border border-slate-300 dark:border-slate-700 font-medium hover:bg-slate-800"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={submitting || !url.trim()}
              onClick={() => submitDownload(true)}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-amber-500/40 bg-amber-500/10 hover:bg-amber-500/20 text-amber-300 font-semibold"
            >
              <Clock className="w-3.5 h-3.5" />
              Download Later
            </button>
            <button
              type="button"
              disabled={submitting || !url.trim()}
              onClick={() => submitDownload(false)}
              className="px-5 py-2 rounded-xl bg-cyan-500 hover:bg-cyan-400 disabled:opacity-50 text-slate-950 font-semibold"
            >
              {submitting ? 'Starting...' : 'Start Download'}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
};
