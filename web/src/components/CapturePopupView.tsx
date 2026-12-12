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
  Sparkles,
  X,
} from 'lucide-react';
import { api } from '../api';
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
    return <Film className={`${className} text-cyan-400`} />;
  }
  if (/\.(mp3|m4a|aac|flac|wav|ogg)$/.test(lower)) {
    return <Music className={`${className} text-emerald-400`} />;
  }
  if (/\.(zip|rar|7z|tar|gz|bz2|tgz|iso|img|dmg)$/.test(lower)) {
    return <FileArchive className={`${className} text-amber-400`} />;
  }
  if (/\.(pdf|ppt|pptx|doc|docx|txt)$/.test(lower)) {
    return <FileText className={`${className} text-sky-400`} />;
  }
  return <File className={`${className} text-cyan-400`} />;
}

export function routeBadgeLabel(routingStatus: RoutingStatus | null): { label: string; tunneled: boolean } {
  if (!routingStatus) return { label: 'Smart Auto', tunneled: false };
  const reason = routingStatus.reason;
  const eff = routingStatus.effective_mode;
  if (eff === 'custom_proxy') return { label: 'Custom Proxy', tunneled: true };
  if (eff === 'system_vpn') {
    if (reason === 'vpn_adapter' || reason === 'system_proxy' || routingStatus.configured_mode === 'system_vpn') {
      return { label: 'Auto: VPN', tunneled: true };
    }
    return { label: 'Direct', tunneled: false };
  }
  if ((routingStatus.active_nic_count || 0) >= 2) {
    return { label: `Dual-ISP (${routingStatus.active_nic_count})`, tunneled: false };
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
    nativeSetTitle('Download File Info — Nexora');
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

  useEffect(() => {
    if (!saveDir && settings?.download_dir && category) {
      const catObj = categories.find((c) => c.name === category);
      if (catObj?.save_dir) {
        setSaveDir(catObj.save_dir);
      }
    }
  }, [category, categories, saveDir, settings?.download_dir]);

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
      setErrMsg(err instanceof Error ? err.message : 'Failed to start download');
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
    const chosen = await nativePickFolder(saveDir || settings?.download_dir || '');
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
  const defaultPlaceholder = settings?.download_dir
    ? `${settings.download_dir}\\${category || 'Other'}`
    : 'Default category folder';

  return (
    <div className="h-screen w-screen overflow-y-auto bg-[#090D16] text-slate-100 flex flex-col justify-between p-4 select-none">
      <div className="space-y-3 min-h-0">
        {/* Header */}
        <div className="flex items-start justify-between gap-3 p-3 rounded-xl bg-slate-900/80 border border-cyan-500/25 shadow-lg shadow-cyan-950/20">
          <div className="flex items-center gap-3 min-w-0">
            <div className="w-10 h-10 rounded-xl bg-cyan-500/10 border border-cyan-500/30 flex items-center justify-center shrink-0">
              <FileTypeIcon filename={displayName} className="w-5 h-5" />
            </div>
            <div className="min-w-0">
              <div className="text-sm font-semibold truncate" title={displayName}>
                {displayName}
              </div>
              <div className="flex flex-wrap items-center gap-1.5 mt-1 text-[11px]">
                <span className="px-2 py-0.5 rounded-full bg-slate-800 text-slate-200 font-mono">
                  {pending?.estimated_size ? formatBytes(pending.estimated_size) : 'Probing size...'}
                </span>
                {(pending?.reliability_score ?? 0) > 0 && (
                  <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-emerald-500/15 text-emerald-300 border border-emerald-500/25">
                    <ShieldCheck className="w-3 h-3" /> {pending?.reliability_score}/100
                  </span>
                )}
              </div>
            </div>
          </div>

          <span
            className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] font-medium border shrink-0 ${
              route.tunneled
                ? 'bg-emerald-500/15 border-emerald-500/35 text-emerald-300'
                : 'bg-cyan-500/15 border-cyan-500/30 text-cyan-300'
            }`}
          >
            <span className={`w-1.5 h-1.5 rounded-full ${route.tunneled ? 'bg-emerald-400' : 'bg-cyan-400'}`} />
            {route.label}
          </span>
        </div>

        {/* Form Fields */}
        <div className="space-y-2.5 text-xs">
          {/* Source URL Pill */}
          <div>
            <label className="block text-[11px] text-slate-400 mb-1">Download URL</label>
            <div className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg bg-slate-900/90 border border-slate-800 font-mono text-[11px] text-slate-300">
              <span className="truncate flex-1 select-text">{pending?.request.url || 'Loading...'}</span>
              <button
                type="button"
                onClick={() => {
                  if (!pending?.request.url) return;
                  navigator.clipboard?.writeText(pending.request.url);
                  setCopiedURL(true);
                  window.setTimeout(() => setCopiedURL(false), 1400);
                }}
                title="Copy URL"
                className="p-1 rounded hover:bg-slate-800 text-slate-400 hover:text-cyan-400 shrink-0"
              >
                {copiedURL ? <Check className="w-3.5 h-3.5 text-emerald-400" /> : <Copy className="w-3.5 h-3.5" />}
              </button>
            </div>
          </div>

          {/* Filename + Category */}
          <div className="grid grid-cols-12 gap-2.5">
            <div className="col-span-7">
              <label className="block text-[11px] text-slate-400 mb-1">Save As</label>
              <input
                type="text"
                value={filename}
                onChange={(e) => {
                  userEditedNameRef.current = true;
                  setFilename(e.target.value);
                }}
                className="w-full px-2.5 py-1.5 rounded-lg bg-slate-900 border border-slate-800 focus:border-cyan-500/60 focus:outline-none text-slate-100"
              />
            </div>
            <div className="col-span-5">
              <label className="block text-[11px] text-slate-400 mb-1">Category</label>
              <div className="flex items-center gap-1">
                <select
                  value={category}
                  onChange={(e) => {
                    userEditedCatRef.current = true;
                    setCategory(e.target.value);
                  }}
                  className="flex-1 min-w-0 px-2 py-1.5 rounded-lg bg-slate-900 border border-slate-800 focus:border-cyan-500/60 focus:outline-none text-slate-100"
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
                  className="p-1.5 rounded-lg bg-slate-900 border border-slate-800 hover:border-cyan-500/50 text-cyan-400"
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
                className="flex-1 px-2.5 py-1 rounded-lg bg-slate-900 border border-cyan-500/40 text-xs focus:outline-none"
              />
              <button type="submit" className="px-3 py-1 rounded-lg bg-cyan-500 text-slate-950 font-semibold">
                Add
              </button>
            </form>
          )}

          {/* Save Path + Native Folder Picker */}
          <div>
            <div className="flex items-center justify-between mb-1">
              <label className="text-[11px] text-slate-400">Save To Folder</label>
              <label className="inline-flex items-center gap-1.5 text-[11px] text-slate-400 cursor-pointer">
                <input
                  type="checkbox"
                  checked={rememberPath}
                  onChange={(e) => setRememberPath(e.target.checked)}
                  className="accent-cyan-500"
                />
                Remember path for {category}
              </label>
            </div>
            <div className="flex items-center gap-1.5">
              <input
                type="text"
                value={saveDir}
                onChange={(e) => setSaveDir(e.target.value)}
                placeholder={defaultPlaceholder}
                className="flex-1 px-2.5 py-1.5 rounded-lg bg-slate-900 border border-slate-800 focus:border-cyan-500/60 focus:outline-none font-mono text-[11px]"
              />
              <button
                type="button"
                onClick={handlePickFolder}
                title="Browse Folder"
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-slate-900 hover:bg-slate-800 border border-slate-700 text-cyan-400 font-semibold"
              >
                <FolderOpen className="w-3.5 h-3.5" /> ...
              </button>
            </div>
          </div>

          {/* 1-Click Recipe + Description */}
          <div className="grid grid-cols-12 gap-2.5">
            <div className="col-span-5">
              <label className="flex items-center gap-1 text-[11px] text-slate-400 mb-1">
                <Sparkles className="w-3 h-3 text-cyan-400" /> Network Recipe
              </label>
              <select
                value={recipeId}
                onChange={(e) => setRecipeId(e.target.value)}
                className="w-full px-2 py-1.5 rounded-lg bg-slate-900 border border-slate-800 focus:border-cyan-500/60 focus:outline-none"
              >
                {recipes.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </select>
            </div>
            <div className="col-span-7">
              <label className="block text-[11px] text-slate-400 mb-1">Description (optional)</label>
              <input
                type="text"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Notes or referer..."
                className="w-full px-2.5 py-1.5 rounded-lg bg-slate-900 border border-slate-800 focus:border-cyan-500/60 focus:outline-none"
              />
            </div>
          </div>
        </div>

        {errMsg && (
          <div className="px-3 py-1.5 rounded-lg bg-rose-500/15 border border-rose-500/30 text-rose-300 text-xs">
            {errMsg}
          </div>
        )}
      </div>

      {/* Footer Actions */}
      <div className="flex items-center justify-between gap-2 pt-3 border-t border-slate-800/80 text-xs">
        <button
          type="button"
          onClick={handleCancel}
          className="inline-flex items-center gap-1.5 px-3 py-2 rounded-xl border border-slate-700 hover:bg-slate-800 text-slate-300"
        >
          <X className="w-3.5 h-3.5" /> Cancel
        </button>

        <div className="flex items-center gap-2">
          <button
            type="button"
            disabled={submitting || !pending}
            onClick={() => handleSubmit(true)}
            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-200 font-medium disabled:opacity-50"
          >
            <Clock className="w-3.5 h-3.5" /> Download Later
          </button>
          <button
            type="button"
            disabled={submitting || !pending}
            onClick={() => handleSubmit(false)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-gradient-to-r from-cyan-500 to-emerald-400 hover:brightness-110 text-slate-950 font-bold shadow-lg shadow-cyan-500/20 disabled:opacity-50"
          >
            <Play className="w-3.5 h-3.5 fill-current" />
            {submitting ? 'Starting...' : 'Start Download'}
          </button>
        </div>
      </div>
    </div>
  );
};
