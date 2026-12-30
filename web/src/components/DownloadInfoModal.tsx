import React, { useEffect, useState } from 'react';
import { Clock, FileArchive, Loader2, Plus, ShieldCheck, Sparkles, X } from 'lucide-react';
import { api } from '../api';
import { destinationPreview, formatFriendlyError } from '../downloadHelpers';
import { formatBytes } from '../format';
import {
  BudgetMode,
  CategoryRule,
  Job,
  DownloadQueue,
  PendingConfirmation,
  PreflightResponse,
  Recipe,
} from '../types';

interface Props {
  open: boolean;
  pending?: PendingConfirmation | null;
  /** Link to prefill, from a drop or the clipboard. */
  initialUrl?: string;
  jobs?: Job[];
  onOpenExisting?: (job: Job) => void;
  recipes: Recipe[];
  categories: CategoryRule[];
  queues: DownloadQueue[];
  defaultDir: string;
  autoCategorize: boolean;
  onClose: () => void;
  onAdded: () => void;
  onCategoriesChanged: () => void;
}

export const DownloadInfoModal: React.FC<Props> = ({
  open,
  pending,
  initialUrl,
  jobs = [],
  onOpenExisting,
  recipes,
  categories,
  queues,
  defaultDir,
  autoCategorize,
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
  // The address the user chose to download again despite an existing copy.
  const [anotherCopyOf, setAnotherCopyOf] = useState('');
  const [errMsg, setErrMsg] = useState('');

  const [newCatOpen, setNewCatOpen] = useState(false);
  const [newCatName, setNewCatName] = useState('');

  useEffect(() => {
    if (!open) return;
    setErrMsg('');
    setAnotherCopyOf('');
    setRememberPath(false);
    if (pending) {
      setUrl(pending.request.url);
      setFilename(pending.suggested_name || pending.request.filename || '');
      setCategory(pending.suggested_category || 'Other');
      setSaveDir('');
      setDescription(pending.request.source_page_url || '');
    } else {
      setUrl(initialUrl || '');
      setFilename('');
      setCategory('');
      setSaveDir('');
      setDescription('');
      setPreflight(null);
    }
  }, [open, pending, initialUrl]);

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
    let current = true;
    const timer = window.setTimeout(async () => {
      setProbing(true);
      setErrMsg('');
      try {
        const res = await api.preflight(trimmed);
        if (!current) return;
        setPreflight(res);
        setFilename((name) => name || res.report.filename || '');
        setCategory((name) => name || res.category || '');
      } catch (e) {
        if (!current) return;
        setPreflight(null);
        setErrMsg(e instanceof Error ? formatFriendlyError(e.message) : 'Preflight failed');
      } finally {
        if (current) setProbing(false);
      }
    }, 450);
    return () => {
      current = false;
      window.clearTimeout(timer);
      setProbing(false);
    };
  }, [url, open]);

  if (!open) return null;

  const suggestedDir = destinationPreview(
    defaultDir, category, categories, autoCategorize, recipes.find(r => r.id === recipeId), pending?.request.save_dir,
  );

  const normalized = (value: string) => {
    try {
      const parsed = new URL(value.trim());
      parsed.hash = '';
      return parsed.href;
    } catch {
      return value.trim();
    }
  };
  const existing =
    !pending && url.trim() && anotherCopyOf !== normalized(url)
      ? jobs.find((j) => j.status !== 'failed' && j.status !== 'canceled' && normalized(j.url) === normalized(url))
      : undefined;

  const submitDownload = async (startPaused: boolean) => {
    if (!url.trim() || existing || submitting) return;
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
      setErrMsg(e instanceof Error ? formatFriendlyError(e.message) : 'Failed to queue download');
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
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div role="dialog" aria-modal="true" aria-label="Add download" className="flex max-h-full w-full max-w-2xl flex-col rounded-lg border border-line bg-surface shadow-dialog overflow-hidden">
        <div className="flex items-center justify-between px-6 py-4 border-b border-line">
          <div className="flex items-center gap-2.5">
            <Sparkles className="w-5 h-5 text-accent" />
            <div>
              <h2 className="text-base font-semibold">
                {pending ? 'New Download' : 'Add URL'}
              </h2>
              <p className="text-[11px] text-fg3">
                Downloads in parts and resumes safely after interruptions
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={handleCancel}
            className="p-1.5 rounded-lg text-fg3 hover:text-fg hover:bg-hover"
          >
            <X className="w-5 h-5" />
          </button>
        </div>

        <div className="min-h-0 px-5 py-3 space-y-3 overflow-y-auto text-xs">
          <div>
            <label className="block font-medium text-fg3 mb-1">URL</label>
            <div className="relative">
              <input
                type="url"
                required
                autoFocus={!pending}
                value={url}
                onChange={(e) => {
                  if (filename === preflight?.report.filename) setFilename('');
                  if (category === preflight?.category) setCategory('');
                  setUrl(e.target.value);
                  setAnotherCopyOf('');
                  setPreflight(null);
                }}
                placeholder="https://example.com/archive.iso"
                className="w-full px-3.5 py-2.5 rounded-xl border border-line bg-surface text-sm focus:outline-none focus:ring-2 focus:ring-accent"
              />
              {probing && <Loader2 className="w-4 h-4 text-accent animate-spin absolute right-3 top-3" />}
            </div>
          </div>

          {existing && (
            <div role="status" className="flex flex-wrap items-center gap-2 border-l-2 border-warn bg-hover px-3 py-2">
              <span className="min-w-0 flex-1 truncate" title={existing.filename}>
                {existing.status === 'completed' ? 'Already downloaded' : 'Already in your list'}: {existing.filename}
              </span>
              <button
                type="button"
                className="btn btn-outline"
                onClick={() => {
                  onOpenExisting?.(existing);
                  onClose();
                }}
              >
                Open Existing
              </button>
              <button type="button" className="btn btn-outline" onClick={() => setAnotherCopyOf(normalized(url))}>
                Download Another Copy
              </button>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-line bg-surface p-3">
            <div className="flex items-center gap-2.5">
              <FileArchive className="w-6 h-6 text-accent" />
              <div>
                <div className="font-semibold text-sm">{filename || 'Pending URL resolution'}</div>
                <div className="text-fg3">
                  Estimated Size: <span className="font-mono text-fg2">{displaySize > 0 ? formatBytes(displaySize) : 'Detecting...'}</span>
                </div>
              </div>
            </div>
            {score > 0 && (
              <span className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-ok/10 text-ok border border-ok/30 font-medium">
                <ShieldCheck className="w-3.5 h-3.5" />
                Resume Support {score}/100 ({preflight?.report.grade || pending?.reliability_grade})
              </span>
            )}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="block font-medium text-fg3">Category</label>
              <div className="flex gap-1.5">
                <select
                  value={category}
                  onChange={(e) => setCategory(e.target.value)}
                  className="flex-1 px-3 py-2 rounded-xl border border-line bg-surface"
                >
                  {!category && <option value="">Auto-detect</option>}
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
                  className="px-2.5 py-2 rounded-xl border border-line hover:bg-hover"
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
                    className="flex-1 px-2.5 py-1.5 rounded-lg border border-line bg-surface"
                  />
                  <button
                    type="button"
                    onClick={handleQuickCreateCategory}
                    className="px-2.5 py-1.5 rounded-lg bg-accent text-white font-semibold"
                  >
                    Add
                  </button>
                </div>
              )}
            </div>

            <div className="space-y-1">
              <label className="block font-medium text-fg3">Filename Override</label>
              <input
                type="text"
                value={filename}
                onChange={(e) => setFilename(e.target.value)}
                placeholder="Auto-detected from server"
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface"
              />
            </div>

            <div className="space-y-1 sm:col-span-2">
              <label className="block font-medium text-fg3">Save As Directory · {saveDir.trim() ? 'Custom' : 'Automatic'}</label>
              <input
                type="text"
                value={saveDir}
                onChange={(e) => setSaveDir(e.target.value)}
                aria-label="Save directory"
                placeholder={suggestedDir || 'Default download folder'}
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface font-mono"
              />
              <label className="inline-flex items-center gap-2 pt-1 cursor-pointer text-fg3">
                <input
                  type="checkbox"
                  checked={rememberPath}
                  onChange={(e) => setRememberPath(e.target.checked)}
                  className="rounded border-line text-accent"
                />
                Remember this path for category &ldquo;{category || 'Other'}&rdquo;
              </label>
            </div>

            <div className="space-y-1">
              <label className="block font-medium text-fg3">Target Queue</label>
              <select
                value={queueId}
                onChange={(e) => setQueueId(e.target.value)}
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface"
              >
                {queues.map((q) => (
                  <option key={q.id} value={q.id}>
                    {q.name}
                  </option>
                ))}
              </select>
            </div>

            <div className="space-y-1">
              <label className="block font-medium text-fg3">Download Preset</label>
              <select
                value={recipeId}
                onChange={(e) => setRecipeId(e.target.value)}
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface"
              >
                {recipes.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </select>
            </div>

            <div className="space-y-1 sm:col-span-2">
              <label className="block font-medium text-fg3">Description / Source Note</label>
              <input
                type="text"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Optional note"
                className="w-full px-3 py-2 rounded-xl border border-line bg-surface"
              />
            </div>

            <label
              className="inline-flex items-center gap-2 cursor-pointer sm:col-span-2 text-fg3"
              title="Connects the way a Chrome browser does, for servers that refuse other download tools."
            >
              <input
                type="checkbox"
                checked={useChromeTLS}
                onChange={(e) => setUseChromeTLS(e.target.checked)}
                className="rounded border-line text-accent"
              />
              Browser-compatible TLS handshake
            </label>
          </div>

          {errMsg && (
            <div className="rounded-xl border border-bad/30 bg-bad/10 p-3 text-bad">
              {errMsg}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 pt-3 border-t border-line">
            <button
              type="button"
              onClick={handleCancel}
              className="px-4 py-2 rounded-xl border border-line font-medium hover:bg-hover"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={submitting || !url.trim() || Boolean(existing)}
              onClick={() => submitDownload(true)}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-warn/30 bg-warn/10 hover:bg-warn/20 text-warn font-semibold"
            >
              <Clock className="w-3.5 h-3.5" />
              Download Later
            </button>
            <button
              type="button"
              disabled={submitting || !url.trim() || Boolean(existing)}
              onClick={() => submitDownload(false)}
              className="px-5 py-2 rounded-xl bg-accent hover:bg-accent/90 disabled:opacity-50 text-white font-semibold"
            >
              {submitting ? 'Starting...' : 'Start Download'}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
};
