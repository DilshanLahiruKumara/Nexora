import React, { useEffect, useRef, useState } from 'react';
import {
  Check,
  Copy,
  File,
  FileArchive,
  FileText,
  Film,
  FolderOpen,
  Music,
  Play,
  Plus,
  Clock,
  ShieldCheck,
  X,
} from 'lucide-react';
import { api } from '../api';
import { destinationPreview, displayAddress, formatFriendlyError } from '../downloadHelpers';
import { formatBytes } from '../format';
import { nativeCloseWindow, nativePickFolder, nativeSetTitle } from '../native';
import {
  CategoryRule,
  Job,
  PendingConfirmation,
  Recipe,
  RoutingStatus,
  Settings,
} from '../types';

interface Props {
  pendingId: string;
  pendingFromWS?: PendingConfirmation | null;
  categories: CategoryRule[];
  recipes: Recipe[];
  settings: Settings | null;
  routingStatus: RoutingStatus | null;
  onStarted: (job: Job) => void;
  onCategoriesChanged: () => void;
}

export function FileTypeIcon({ filename, className = 'w-5 h-5' }: { filename: string; className?: string }) {
  const lower = filename.toLowerCase();
  if (/\.(mp4|mkv|webm|mov|avi|flv|3gp|m4v|mpeg|mpg|wmv)$/.test(lower)) {
    return <Film className={`${className} text-accent`} />;
  }
  if (/\.(mp3|m4a|aac|flac|wav|ogg)$/.test(lower)) {
    return <Music className={`${className} text-ok`} />;
  }
  if (/\.(zip|rar|7z|tar|gz|bz2|tgz|iso|img|dmg)$/.test(lower)) {
    return <FileArchive className={`${className} text-warn`} />;
  }
  if (/\.(pdf|ppt|pptx|doc|docx|txt)$/.test(lower)) {
    return <FileText className={`${className} text-accent`} />;
  }
  return <File className={`${className} text-accent`} />;
}

export function routeBadgeLabel(routingStatus: RoutingStatus | null): { label: string; tunneled: boolean } {
  if (!routingStatus) return { label: 'Auto', tunneled: false };
  const reason = routingStatus.reason;
  const eff = routingStatus.effective_mode;
  if (eff === 'custom_proxy') return { label: 'Custom Proxy', tunneled: true };
  if (eff === 'system_vpn') {
    if (reason === 'single_nic_os_default') return { label: 'Auto (OS default)', tunneled: false };
    return { label: routingStatus.configured_mode === 'auto' ? 'Auto: VPN / Proxy' : 'VPN / Proxy', tunneled: true };
  }
  if ((routingStatus.active_nic_count || 0) >= 2) {
    return { label: `${routingStatus.active_nic_count} adapters`, tunneled: false };
  }
  return { label: 'Direct', tunneled: false };
}

export const CapturePopupView: React.FC<Props> = ({
  pendingId,
  pendingFromWS,
  categories,
  recipes,
  settings,
  routingStatus,
  onStarted,
  onCategoriesChanged,
}) => {
  const [pending, setPending] = useState<PendingConfirmation | null>(pendingFromWS || null);
  const [filename, setFilename] = useState('');
  const [category, setCategory] = useState('Other');
  const [saveDir, setSaveDir] = useState('');
  const [rememberPath, setRememberPath] = useState(false);
  const [recipeId, setRecipeId] = useState('max-speed');
  const [description, setDescription] = useState('');
  const [newCatOpen, setNewCatOpen] = useState(false);
  const [newCatName, setNewCatName] = useState('');
  const [copiedURL, setCopiedURL] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errMsg, setErrMsg] = useState('');
  const initializedRef = useRef(false);
  const userEditedNameRef = useRef(false);
  const userEditedCatRef = useRef(false);

  useEffect(() => {
    nativeSetTitle('New Download — Nexora');
  }, []);

  useEffect(() => {
    let active = true;
    const fetchOnce = async () => {
      try {
        const res = await api.getPending(pendingId);
        if (!active) return;
        setPending(res);
        if (!initializedRef.current) {
          initializedRef.current = true;
          setFilename(res.suggested_name || res.request.filename || 'download');
          setCategory(res.suggested_category || 'Other');
          setDescription(res.request.source_page_url || '');
        } else {
          if (!userEditedNameRef.current && res.suggested_name) {
            setFilename(res.suggested_name);
          }
          if (!userEditedCatRef.current && res.suggested_category) {
            setCategory(res.suggested_category);
          }
        }
      } catch {
        // ignore if already confirmed or unavailable
      }
    };
    fetchOnce();
    const timer = window.setInterval(fetchOnce, 900);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [pendingId]);

  useEffect(() => {
    if (!pendingFromWS) return;
    setPending(pendingFromWS);
    if (!initializedRef.current) {
      initializedRef.current = true;
      setFilename(pendingFromWS.suggested_name || pendingFromWS.request.filename || 'download');
      setCategory(pendingFromWS.suggested_category || 'Other');
      setDescription(pendingFromWS.request.source_page_url || '');
    } else {
      if (!userEditedNameRef.current && pendingFromWS.suggested_name) {
        setFilename(pendingFromWS.suggested_name);
      }
      if (!userEditedCatRef.current && pendingFromWS.suggested_category) {
        setCategory(pendingFromWS.suggested_category);
      }
    }
  }, [pendingFromWS]);

  const handleCancel = async () => {
    try {
      await api.dismissPending(pendingId);
    } catch {
      // ignore
    }
    await nativeCloseWindow();
  };

  const handleSubmit = async (startPaused: boolean) => {
    if (!pending || submitting) return;
    setSubmitting(true);
    setErrMsg('');
    try {
      const rec = recipes.find((r) => r.id === recipeId);
      const job = await api.confirmPending(pendingId, {
        filename: filename.trim() || undefined,
        save_dir: saveDir.trim() || undefined,
        category: category || undefined,
        remember_category_path: rememberPath,
        recipe_id: recipeId || undefined,
        budget_mode: rec?.budget_mode || 'full_aggregate',
        description: description.trim() || undefined,
        start_paused: startPaused,
        total_size: pending.estimated_size || 0,
        reliability_score: pending.reliability_score || 0,
        reliability_grade: pending.reliability_grade || '',
      });
      if (startPaused) {
        await nativeCloseWindow();
      } else {
        onStarted(job);
      }
    } catch (err) {
      setErrMsg(err instanceof Error ? formatFriendlyError(err.message) : 'Failed to start download');
      setSubmitting(false);
    }
  };

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        handleCancel();
      } else if (e.key === 'Enter' && !newCatOpen) {
        const tag = (document.activeElement as HTMLElement | null)?.tagName;
        if (tag !== 'BUTTON' && tag !== 'SELECT') {
          e.preventDefault();
          handleSubmit(false);
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  const handlePickFolder = async () => {
    const chosen = await nativePickFolder(saveDir || suggestedDir);
    if (chosen) setSaveDir(chosen);
  };

  const handleCreateCategory = async (e: React.FormEvent) => {
    e.preventDefault();
    const n = newCatName.trim();
    if (!n) return;
    await api.saveCategory({ id: n.toLowerCase().replace(/\s+/g, '-'), name: n, builtin: false, extensions: [] });
    onCategoriesChanged();
    setCategory(n);
    setNewCatName('');
    setNewCatOpen(false);
  };

  const route = routeBadgeLabel(routingStatus);
  const displayName = filename || pending?.suggested_name || 'Incoming Download';
  const recipe = recipes.find((r) => r.id === recipeId);
  const suggestedDir = destinationPreview(
    settings?.download_dir || '', category, categories, !!settings?.auto_categorize, recipe, pending?.request.save_dir,
  );

  return (
    <div className="h-screen w-screen overflow-y-auto bg-canvas text-fg flex flex-col justify-between p-4 select-none">
      <div className="space-y-3 min-h-0">
        {/* Header */}
        <div className="flex items-start justify-between gap-3 p-3 rounded-xl bg-surface border border-accent/30">
          <div className="flex items-center gap-3 min-w-0">
            <div className="w-10 h-10 rounded-xl bg-accent/10 border border-accent/30 flex items-center justify-center shrink-0">
              <FileTypeIcon filename={displayName} className="w-5 h-5" />
            </div>
            <div className="min-w-0">
              <div className="text-sm font-semibold truncate" title={displayName}>
                {displayName}
              </div>
              <div className="flex flex-wrap items-center gap-1.5 mt-1 text-[11px]">
                <span className="px-2 py-0.5 rounded bg-hover text-fg font-mono">
                  {pending?.estimated_size ? formatBytes(pending.estimated_size) : 'Checking size…'}
                </span>
                {(pending?.reliability_score ?? 0) > 0 && (
                  <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-ok/10 text-ok border border-ok/30">
                    <ShieldCheck className="w-3 h-3" /> Resume Support {pending?.reliability_score}/100
                  </span>
                )}
              </div>
            </div>
          </div>

          <span
            className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded text-[11px] font-medium border shrink-0 ${
              route.tunneled
                ? 'bg-ok/10 border-ok/30 text-ok'
                : 'bg-accent/10 border-accent/30 text-accent'
            }`}
          >
            <span className={`w-1.5 h-1.5 rounded-full ${route.tunneled ? 'bg-ok' : 'bg-accent'}`} />
            {route.label}
          </span>
        </div>

        {/* Form Fields */}
        <div className="space-y-2.5 text-xs">
          {/* Source URL Pill */}
          <div>
            <label className="block text-[11px] text-fg3 mb-1">Download URL</label>
            <div className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg bg-surface border border-line font-mono text-[11px] text-fg2">
              <span className="truncate flex-1 select-text">{displayAddress(pending?.request.url || 'Loading...')}</span>
              <button
                type="button"
                onClick={() => {
                  if (!pending?.request.url) return;
                  navigator.clipboard?.writeText(pending.request.url);
                  setCopiedURL(true);
                  window.setTimeout(() => setCopiedURL(false), 1400);
                }}
                title="Copy URL"
                className="p-1 rounded hover:bg-hover text-fg3 hover:text-accent shrink-0"
              >
                {copiedURL ? <Check className="w-3.5 h-3.5 text-ok" /> : <Copy className="w-3.5 h-3.5" />}
              </button>
            </div>
          </div>

          {/* Filename + Category */}
          <div className="grid grid-cols-12 gap-2.5">
            <div className="col-span-7">
              <label className="block text-[11px] text-fg3 mb-1">Save As</label>
              <input
                type="text"
                value={filename}
                onChange={(e) => {
                  userEditedNameRef.current = true;
                  setFilename(e.target.value);
                }}
                className="w-full px-2.5 py-1.5 rounded-lg bg-surface border border-line focus:border-accent/30 focus:outline-none text-fg"
              />
            </div>
            <div className="col-span-5">
              <label className="block text-[11px] text-fg3 mb-1">Category</label>
              <div className="flex items-center gap-1">
                <select
                  value={category}
                  onChange={(e) => {
                    userEditedCatRef.current = true;
                    setCategory(e.target.value);
                  }}
                  className="flex-1 min-w-0 px-2 py-1.5 rounded-lg bg-surface border border-line focus:border-accent/30 focus:outline-none text-fg"
                >
                  {categories.map((c) => (
                    <option key={c.id} value={c.name}>
                      {c.name}
                    </option>
                  ))}
                  {!categories.some((c) => c.name === category) && (
                    <option value={category}>{category}</option>
                  )}
                </select>
                <button
                  type="button"
                  onClick={() => setNewCatOpen((v) => !v)}
                  title="New Category"
                  className="p-1.5 rounded-lg bg-surface border border-line hover:border-accent/30 text-accent"
                >
                  <Plus className="w-3.5 h-3.5" />
                </button>
              </div>
            </div>
          </div>

          {newCatOpen && (
            <form onSubmit={handleCreateCategory} className="flex items-center gap-2">
              <input
                type="text"
                value={newCatName}
                onChange={(e) => setNewCatName(e.target.value)}
                placeholder="New category name..."
                className="flex-1 px-2.5 py-1 rounded-lg bg-surface border border-accent/30 text-xs focus:outline-none"
              />
              <button type="submit" className="px-3 py-1 rounded-lg bg-accent text-white font-semibold">
                Add
              </button>
            </form>
          )}

          {/* Save Path + Native Folder Picker */}
          <div>
            <div className="flex items-center justify-between mb-1">
              <label className="text-[11px] text-fg3">Save To Folder · {saveDir.trim() ? 'Custom' : 'Automatic'}</label>
              <label className="inline-flex items-center gap-1.5 text-[11px] text-fg3 cursor-pointer">
                <input
                  type="checkbox"
                  checked={rememberPath}
                  onChange={(e) => setRememberPath(e.target.checked)}
                  className="accent-accent"
                />
                Remember path for {category}
              </label>
            </div>
            <div className="flex items-center gap-1.5">
              <input
                type="text"
                value={saveDir}
                onChange={(e) => setSaveDir(e.target.value)}
                aria-label="Save directory"
                placeholder={suggestedDir || 'Default download folder'}
                className="flex-1 px-2.5 py-1.5 rounded-lg bg-surface border border-line focus:border-accent/30 focus:outline-none font-mono text-[11px]"
              />
              <button
                type="button"
                onClick={handlePickFolder}
                title="Browse Folder"
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-surface hover:bg-hover border border-line text-accent font-semibold"
              >
                <FolderOpen className="w-3.5 h-3.5" /> ...
              </button>
            </div>
          </div>

          {/* Preset + Description */}
          <div className="grid grid-cols-12 gap-2.5">
            <div className="col-span-5">
              <label className="flex items-center gap-1 text-[11px] text-fg3 mb-1">
                Download Preset
              </label>
              <select
                value={recipeId}
                onChange={(e) => setRecipeId(e.target.value)}
                className="w-full px-2 py-1.5 rounded-lg bg-surface border border-line focus:border-accent/30 focus:outline-none"
              >
                {recipes.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </select>
            </div>
            <div className="col-span-7">
              <label className="block text-[11px] text-fg3 mb-1">Description (optional)</label>
              <input
                type="text"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Notes or referer..."
                className="w-full px-2.5 py-1.5 rounded-lg bg-surface border border-line focus:border-accent/30 focus:outline-none"
              />
            </div>
          </div>
        </div>

        {errMsg && (
          <div className="px-3 py-1.5 rounded-lg bg-bad/10 border border-bad/30 text-bad text-xs">
            {errMsg}
          </div>
        )}
      </div>

      {/* Footer Actions */}
      <div className="flex items-center justify-between gap-2 pt-3 border-t border-line text-xs">
        <button
          type="button"
          onClick={handleCancel}
          className="inline-flex items-center gap-1.5 px-3 py-2 rounded-xl border border-line hover:bg-hover text-fg2"
        >
          <X className="w-3.5 h-3.5" /> Cancel
        </button>

        <div className="flex items-center gap-2">
          <button
            type="button"
            disabled={submitting || !pending}
            onClick={() => handleSubmit(true)}
            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl bg-hover hover:bg-line text-fg font-medium disabled:opacity-50"
          >
            <Clock className="w-3.5 h-3.5" /> Download Later
          </button>
          <button
            type="button"
            disabled={submitting || !pending}
            onClick={() => handleSubmit(false)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded text-white font-medium disabled:opacity-50 bg-accent hover:bg-accent/90"
          >
            <Play className="w-3.5 h-3.5 fill-current" />
            {submitting ? 'Starting...' : 'Start Download'}
          </button>
        </div>
      </div>
    </div>
  );
};
