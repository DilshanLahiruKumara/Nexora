import React, { useEffect, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  Film,
  Loader2,
  Radio,
  Search,
  ShieldAlert,
  Terminal,
} from 'lucide-react';
import { api } from '../api';
import { formatBytes } from '../format';
import {
  BudgetMode,
  DetectedMedia,
  MediaInfo,
  Recipe,
  ToolsStatusReport,
} from '../types';

interface Props {
  recipes: Recipe[];
  detectedMedia: DetectedMedia[];
  defaultDir: string;
  onQueued: () => void;
}

export const MediaView: React.FC<Props> = ({
  recipes,
  detectedMedia,
  defaultDir,
  onQueued,
}) => {
  const [tools, setTools] = useState<ToolsStatusReport | null>(null);
  const [url, setUrl] = useState('');
  const [probing, setProbing] = useState(false);
  const [probeErr, setProbeErr] = useState('');
  const [info, setInfo] = useState<MediaInfo | null>(null);

  const [quality, setQuality] = useState('best');
  const [videoFormatId, setVideoFormatId] = useState('');
  const [convertPreset, setConvertPreset] = useState<'original' | 'mp4' | 'mp3' | 'm4a'>('original');
  const [subtitleLang, setSubtitleLang] = useState('');
  const [recipeId, setRecipeId] = useState('max-speed');
  const [budgetMode, setBudgetMode] = useState<BudgetMode>('full_aggregate');
  const [useChromeTLS, setUseChromeTLS] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [submitErr, setSubmitErr] = useState('');

  useEffect(() => {
    api.getToolsStatus().then(setTools).catch(() => {});
  }, []);

  useEffect(() => {
    const r = recipes.find((x) => x.id === recipeId);
    if (r) {
      setBudgetMode(r.budget_mode);
    }
  }, [recipeId, recipes]);

  const handleAnalyze = async (targetUrl?: string) => {
    const clean = (targetUrl ?? url).trim();
    if (!clean) return;
    if (targetUrl) setUrl(clean);
    setProbing(true);
    setProbeErr('');
    setSubmitErr('');
    setInfo(null);
    setVideoFormatId('');
    setSubtitleLang('');
    try {
      const res = await api.probeMedia(clean, false);
      setInfo(res);
    } catch (e) {
      setProbeErr(e instanceof Error ? e.message : 'Media probe failed');
    } finally {
      setProbing(false);
    }
  };

  const handleDownload = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!url.trim()) return;
    setSubmitting(true);
    setSubmitErr('');
    try {
      await api.addMediaJob({
        url: url.trim(),
        title: info?.title,
        save_dir: defaultDir || undefined,
        quality,
        video_format_id: videoFormatId || undefined,
        convert_preset: convertPreset,
        subtitle_lang: subtitleLang || undefined,
        recipe_id: recipeId || undefined,
        budget_mode: budgetMode,
        use_chrome_tls: useChromeTLS,
      });
      onQueued();
    } catch (e) {
      setSubmitErr(e instanceof Error ? e.message : 'Failed to queue media download');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="space-y-5">
      {/* Sidecar Tools Banner */}
      {tools && (
        <div className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 p-4 flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-3">
            <div className="flex items-center gap-2 text-xs font-semibold text-slate-500 dark:text-slate-400 uppercase tracking-wider">
              <Terminal className="w-4 h-4 text-cyan-400" />
              Media Engine Sidecars
            </div>
            {tools.tools.map((t) => (
              <span
                key={t.name}
                title={t.path || 'Not installed'}
                className={`inline-flex items-center gap-1.5 text-xs px-2.5 py-1 rounded-full border ${
                  t.available
                    ? 'bg-emerald-500/15 text-emerald-400 border-emerald-500/30'
                    : 'bg-amber-500/15 text-amber-400 border-amber-500/30'
                }`}
              >
                {t.available ? <CheckCircle2 className="w-3.5 h-3.5" /> : <AlertTriangle className="w-3.5 h-3.5" />}
                {t.name}: {t.available ? 'Ready' : 'Missing'}
              </span>
            ))}
          </div>
          {!tools.ready && (
            <div className="text-xs text-slate-500 dark:text-slate-400">
              Direct <code className="px-1 py-0.5 rounded bg-slate-800 text-cyan-300">.m3u8</code> /{' '}
              <code className="px-1 py-0.5 rounded bg-slate-800 text-cyan-300">.mpd</code> works natively. For webpage extraction &amp; muxing, run:{' '}
              <code className="px-1.5 py-0.5 rounded bg-slate-800 text-amber-300">{tools.winget_hint}</code>
            </div>
          )}
        </div>
      )}

      {/* Media URL Analyzer Card */}
      <div className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 p-5 space-y-4">
        <div className="flex items-center gap-2">
          <Film className="w-5 h-5 text-cyan-400" />
          <div>
            <h2 className="text-sm font-semibold">Media Grabber (Multi-NIC HLS / DASH / yt-dlp Extractor)</h2>
            <p className="text-xs text-slate-500">
              Paste any video page URL, HLS (.m3u8), or DASH (.mpd) manifest. Bulk segments always accelerate over all Nexora interfaces.
            </p>
          </div>
        </div>

        <div className="flex flex-wrap gap-2">
          <input
            type="url"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder="https://example.com/watch/... or https://cdn.example.com/master.m3u8"
            className="flex-1 min-w-[260px] px-3.5 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 text-sm focus:outline-none focus:ring-2 focus:ring-cyan-500"
          />
          <button
            type="button"
            disabled={probing || !url.trim()}
            onClick={() => handleAnalyze()}
            className="inline-flex items-center gap-2 px-4 py-2 rounded-xl bg-cyan-500 hover:bg-cyan-400 disabled:opacity-50 text-slate-950 font-semibold text-sm"
          >
            {probing ? <Loader2 className="w-4 h-4 animate-spin" /> : <Search className="w-4 h-4" />}
            Analyze Media
          </button>
        </div>

        {probeErr && (
          <div className="flex items-start gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-300">
            <ShieldAlert className="w-4 h-4 shrink-0 mt-0.5 text-rose-400" />
            <span>{probeErr}</span>
          </div>
        )}

        {info && (
          <form onSubmit={handleDownload} className="pt-2 border-t border-slate-200 dark:border-slate-800 space-y-4">
            <div className="flex flex-wrap gap-4 items-center">
              {info.thumbnail && (
                <img
                  src={info.thumbnail}
                  alt={info.title}
                  className="w-36 h-20 object-cover rounded-xl border border-slate-700"
                />
              )}
              <div className="min-w-0 flex-1 space-y-1">
                <div className="font-semibold text-sm truncate">{info.title}</div>
                <div className="flex flex-wrap items-center gap-2 text-xs text-slate-500">
                  <span className="px-2 py-0.5 rounded-full bg-cyan-500/15 text-cyan-400 border border-cyan-500/30">
                    {info.extractor} ({info.direct_kind})
                  </span>
                  {info.uploader && <span>{info.uploader}</span>}
                  {info.duration ? <span>&bull; {Math.round(info.duration)}s</span> : null}
                  <span>&bull; {info.formats.length} stream(s)</span>
                </div>
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-xs">
              <div className="space-y-1">
                <label className="block text-slate-400 font-medium">Quality Target</label>
                <select
                  value={quality}
                  onChange={(e) => setQuality(e.target.value)}
                  className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
                >
                  <option value="best">Best Available</option>
                  <option value="2160p">4K (2160p)</option>
                  <option value="1440p">1440p</option>
                  <option value="1080p">1080p Full HD</option>
                  <option value="720p">720p HD</option>
                  <option value="audio">Audio Only</option>
                </select>
              </div>

              <div className="space-y-1">
                <label className="block text-slate-400 font-medium">Exact Stream Override</label>
                <select
                  value={videoFormatId}
                  onChange={(e) => setVideoFormatId(e.target.value)}
                  className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
                >
                  <option value="">Auto-select by quality</option>
                  {info.formats.map((f) => (
                    <option key={f.format_id} value={f.format_id}>
                      {f.label} {f.filesize ? `(${formatBytes(f.filesize)})` : ''}
                    </option>
                  ))}
                </select>
              </div>

              <div className="space-y-1">
                <label className="block text-slate-400 font-medium">Conversion / Output Preset</label>
                <select
                  value={convertPreset}
                  onChange={(e) => setConvertPreset(e.target.value as 'original' | 'mp4' | 'mp3' | 'm4a')}
                  className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
                >
                  <option value="original">Original (Lossless Remux)</option>
                  <option value="mp4">MP4 (H.264 + AAC)</option>
                  <option value="mp3">Audio Only (MP3 320k)</option>
                  <option value="m4a">Audio Only (M4A / AAC)</option>
                </select>
              </div>

              <div className="space-y-1">
                <label className="block text-slate-400 font-medium">Subtitles</label>
                <select
                  value={subtitleLang}
                  onChange={(e) => setSubtitleLang(e.target.value)}
                  className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
                >
                  <option value="">None</option>
                  {(info.subtitles || []).map((s) => (
                    <option key={s.lang} value={s.lang}>
                      {s.name || s.lang} (.{s.ext})
                    </option>
                  ))}
                </select>
              </div>

              <div className="space-y-1">
                <label className="block text-slate-400 font-medium">Recipe / Boost Budget</label>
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

              <label className="flex items-center gap-2 pt-5 cursor-pointer select-none">
                <input
                  type="checkbox"
                  checked={useChromeTLS}
                  onChange={(e) => setUseChromeTLS(e.target.checked)}
                  className="rounded border-slate-600 bg-slate-950 text-cyan-500"
                />
                <span>Use Chrome TLS Fingerprint (uTLS)</span>
              </label>
            </div>

            {submitErr && (
              <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-300">
                {submitErr}
              </div>
            )}

            <div className="flex justify-end">
              <button
                type="submit"
                disabled={submitting}
                className="inline-flex items-center gap-2 px-5 py-2.5 rounded-xl bg-emerald-500 hover:bg-emerald-400 disabled:opacity-50 text-slate-950 font-semibold text-sm"
              >
                <Download className="w-4 h-4" />
                {submitting ? 'Queueing Media...' : 'Download with Multi-Interface Engine'}
              </button>
            </div>
          </form>
        )}
      </div>

      {/* Browser-Detected Media Streams */}
      <div className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 p-5 space-y-3">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Radio className="w-4 h-4 text-cyan-400" />
            <h3 className="text-sm font-semibold">Detected Browser Media Streams</h3>
          </div>
          <span className="text-xs px-2 py-0.5 rounded-full bg-slate-200 dark:bg-slate-800 font-mono">
            {detectedMedia.length}
          </span>
        </div>

        {detectedMedia.length === 0 ? (
          <div className="rounded-xl border border-dashed border-slate-300 dark:border-slate-800 p-8 text-center text-xs text-slate-500">
            Streams captured by the Nexora MV3 Browser Extension will appear here for 1-click multi-interface probing and download.
          </div>
        ) : (
          <div className="space-y-2">
            {detectedMedia.map((m) => (
              <div
                key={m.id}
                className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-950/60 p-3"
              >
                <div className="min-w-0 flex-1">
                  <div className="font-medium text-xs truncate">
                    {m.filename || m.tab_title || m.url}
                  </div>
                  <div className="text-[11px] text-slate-500 truncate">
                    {m.mime_type || 'stream'}
                    {m.content_length ? ` • ${formatBytes(m.content_length)}` : ''}
                    {m.tab_title ? ` • ${m.tab_title}` : ''}
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => handleAnalyze(m.url)}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-cyan-500/15 hover:bg-cyan-500/25 text-cyan-400 border border-cyan-500/30 text-xs font-medium"
                >
                  <Search className="w-3.5 h-3.5" />
                  Probe &amp; Download
                </button>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};
