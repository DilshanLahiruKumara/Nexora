import React, { useState } from 'react';
import {
  CheckSquare,
  Download,
  Magnet,
  Pause,
  Play,
  ShieldAlert,
  ShieldCheck,
  Square,
  StopCircle,
  Trash2,
  Upload,
} from 'lucide-react';
import { api } from '../api';
import { formatBytes, formatSpeed } from '../format';
import { InterfaceOverview, TorrentProbeInfo, TorrentSnapshot } from '../types';

interface Props {
  torrents: TorrentSnapshot[];
  interfaces: InterfaceOverview[];
  defaultDir: string;
  onChanged: () => void;
}

export const TorrentsView: React.FC<Props> = ({
  torrents,
  interfaces,
  defaultDir,
  onChanged,
}) => {
  const [magnetInput, setMagnetInput] = useState('');
  const [torrentB64, setTorrentB64] = useState('');
  const [probeInfo, setProbeInfo] = useState<TorrentProbeInfo | null>(null);
  const [selectedFiles, setSelectedFiles] = useState<number[]>([]);
  const [interfaceId, setInterfaceId] = useState('');
  const [autoStopSeeding, setAutoStopSeeding] = useState(false);
  const [seedRatio, setSeedRatio] = useState(1.5);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const unlimitedIfaces = interfaces.filter((i) => !i.interface.likely_metered);

  const handleFileUpload = (file: File) => {
    const reader = new FileReader();
    reader.onload = async () => {
      const result = String(reader.result || '');
      const b64 = result.includes(',') ? result.split(',')[1] : result;
      setTorrentB64(b64);
      setMagnetInput(file.name);
      setError('');
      try {
        const info = await api.probeTorrent({ torrent_base64: b64 });
        setProbeInfo(info);
        setSelectedFiles((info.files || []).map((f) => f.index));
      } catch (e) {
        setError(e instanceof Error ? e.message : 'Failed to parse .torrent file');
      }
    };
    reader.readAsDataURL(file);
  };

  const handleProbeMagnet = async () => {
    if (!magnetInput.trim()) return;
    setError('');
    try {
      const info = await api.probeTorrent({
        magnet_or_path: torrentB64 ? undefined : magnetInput.trim(),
        torrent_base64: torrentB64 || undefined,
      });
      setProbeInfo(info);
      setSelectedFiles((info.files || []).map((f) => f.index));
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Torrent probe failed');
    }
  };

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!magnetInput.trim() && !torrentB64) return;
    setBusy(true);
    setError('');
    try {
      await api.addTorrent({
        magnet_or_path: torrentB64 ? undefined : magnetInput.trim(),
        torrent_base64: torrentB64 || undefined,
        save_dir: defaultDir ? `${defaultDir}\\Torrents` : undefined,
        selected_files: selectedFiles,
        interface_id: interfaceId || undefined,
        auto_stop_seeding: autoStopSeeding,
        seed_ratio_limit: seedRatio,
      });
      setMagnetInput('');
      setTorrentB64('');
      setProbeInfo(null);
      setSelectedFiles([]);
      onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Failed to add torrent');
    } finally {
      setBusy(false);
    }
  };

  const toggleProbeFile = (idx: number) => {
    setSelectedFiles((prev) =>
      prev.includes(idx) ? prev.filter((x) => x !== idx) : [...prev, idx]
    );
  };

  return (
    <div className="space-y-5">
      {/* Add Magnet / .torrent Card */}
      <form
        onSubmit={handleAdd}
        className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 p-5 space-y-4"
      >
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <Magnet className="w-5 h-5 text-cyan-400" />
            <div>
              <h2 className="text-sm font-semibold">BitTorrent &amp; Magnet Engine (Kill-Switch Protected)</h2>
              <p className="text-xs text-slate-500">
                Strictly bound to a single unlimited network interface — never leaks traffic onto metered links.
              </p>
            </div>
          </div>

          <label className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-300 dark:border-slate-700 text-xs font-medium cursor-pointer hover:bg-slate-100 dark:hover:bg-slate-800">
            <Upload className="w-3.5 h-3.5 text-cyan-400" />
            Load .torrent File
            <input
              type="file"
              accept=".torrent"
              className="hidden"
              onChange={(e) => {
                const f = e.target.files?.[0];
                if (f) handleFileUpload(f);
              }}
            />
          </label>
        </div>

        <div className="flex flex-wrap gap-2">
          <input
            type="text"
            value={magnetInput}
            onChange={(e) => {
              setMagnetInput(e.target.value);
              setTorrentB64('');
            }}
            placeholder="Paste magnet:?xt=urn:btih:... or upload a .torrent file"
            className="flex-1 min-w-[260px] px-3.5 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 text-sm focus:outline-none focus:ring-2 focus:ring-cyan-500"
          />
          <button
            type="button"
            onClick={handleProbeMagnet}
            className="px-3.5 py-2 rounded-xl border border-slate-300 dark:border-slate-700 text-xs font-medium hover:bg-slate-800"
          >
            Inspect
          </button>
          <button
            type="submit"
            disabled={busy || (!magnetInput.trim() && !torrentB64)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-cyan-500 hover:bg-cyan-400 disabled:opacity-50 text-slate-950 font-semibold text-sm"
          >
            <Download className="w-4 h-4" />
            {busy ? 'Starting...' : 'Add Torrent'}
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-xs">
          <div className="space-y-1">
            <label className="block text-slate-400 font-medium">Bind Unlimited Interface</label>
            <select
              value={interfaceId}
              onChange={(e) => setInterfaceId(e.target.value)}
              className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950"
            >
              <option value="">Auto-select best unlimited NIC</option>
              {unlimitedIfaces.map((i) => (
                <option key={i.stable_id} value={i.stable_id}>
                  {i.interface.friendly_name} ({i.interface.local_ipv4})
                </option>
              ))}
            </select>
          </div>

          <div className="space-y-1">
            <label className="block text-slate-400 font-medium">Seed Ratio Cap</label>
            <input
              type="number"
              min={0}
              step={0.1}
              value={seedRatio}
              onChange={(e) => setSeedRatio(Number(e.target.value))}
              className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 font-mono"
            />
          </div>

          <label className="flex items-center gap-2 pt-5 cursor-pointer select-none">
            <input
              type="checkbox"
              checked={autoStopSeeding}
              onChange={(e) => setAutoStopSeeding(e.target.checked)}
              className="rounded border-slate-600 text-cyan-500"
            />
            <span>Auto-stop seeding at completion / cap</span>
          </label>
        </div>

        {probeInfo && probeInfo.files && probeInfo.files.length > 0 && (
          <div className="rounded-xl border border-slate-200 dark:border-slate-800 p-3 bg-slate-50/70 dark:bg-slate-950/60 space-y-2 text-xs">
            <div className="font-semibold flex items-center justify-between">
              <span>Select Files in &ldquo;{probeInfo.name}&rdquo; ({formatBytes(probeInfo.total_bytes)})</span>
              <span className="text-slate-400">{selectedFiles.length} / {probeInfo.files.length} selected</span>
            </div>
            <div className="max-h-40 overflow-y-auto space-y-1">
              {probeInfo.files.map((f) => {
                const checked = selectedFiles.includes(f.index);
                return (
                  <button
                    key={f.index}
                    type="button"
                    onClick={() => toggleProbeFile(f.index)}
                    className="w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg hover:bg-slate-800/60 text-left"
                  >
                    <span className="inline-flex items-center gap-2 truncate">
                      {checked ? <CheckSquare className="w-3.5 h-3.5 text-cyan-400" /> : <Square className="w-3.5 h-3.5 text-slate-500" />}
                      <span className="truncate">{f.path}</span>
                    </span>
                    <span className="font-mono text-slate-400 shrink-0 ml-2">{formatBytes(f.length)}</span>
                  </button>
                );
              })}
            </div>
          </div>
        )}

        {error && (
          <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-300">
            {error}
          </div>
        )}
      </form>

      {/* Active & Saved Torrents List */}
      <div className="space-y-3">
        {torrents.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-slate-300 dark:border-slate-800 p-10 text-center text-xs text-slate-500">
            No torrents queued yet. Paste a magnet link or upload a <code>.torrent</code> file above.
          </div>
        ) : (
          torrents.map((t) => {
            const pct = t.total_bytes > 0 ? Math.min(100, (t.downloaded_bytes / t.total_bytes) * 100) : 0;
            return (
              <div
                key={t.id}
                className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 p-4 space-y-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold text-sm truncate">{t.name}</span>
                      <span className="text-[11px] px-2 py-0.5 rounded-full bg-cyan-500/15 text-cyan-400 border border-cyan-500/30 capitalize">
                        {t.status.replace('_', ' ')}
                      </span>
                      {t.kill_switch_tripped ? (
                        <span className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded-full bg-rose-500/15 text-rose-300 border border-rose-500/30">
                          <ShieldAlert className="w-3 h-3" />
                          Kill-Switch Tripped
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded-full bg-emerald-500/15 text-emerald-400 border border-emerald-500/30">
                          <ShieldCheck className="w-3 h-3" />
                          Kill-Switch Armed ({t.bound_iface_name})
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-slate-500 font-mono">
                      Hash: {t.info_hash} &bull; Peers: {t.peers_connected} (Seeders: {t.seeders}, Leechers: {t.leechers}) &bull; Ratio: {t.share_ratio.toFixed(2)}
                    </div>
                  </div>

                  <div className="flex items-center gap-1.5">
                    {t.status === 'downloading' || t.status === 'seeding' ? (
                      <button
                        type="button"
                        onClick={() => api.torrentAction(t.id, 'pause').then(onChanged)}
                        title="Pause"
                        className="p-2 rounded-xl hover:bg-slate-800 text-amber-400"
                      >
                        <Pause className="w-4 h-4" />
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => api.torrentAction(t.id, 'resume').then(onChanged)}
                        title="Resume"
                        className="p-2 rounded-xl hover:bg-slate-800 text-emerald-400"
                      >
                        <Play className="w-4 h-4" />
                      </button>
                    )}
                    {t.status === 'seeding' && (
                      <button
                        type="button"
                        onClick={() => api.torrentAction(t.id, 'stop-seeding').then(onChanged)}
                        title="Stop Seeding"
                        className="p-2 rounded-xl hover:bg-slate-800 text-cyan-400"
                      >
                        <StopCircle className="w-4 h-4" />
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => api.deleteTorrent(t.id, false).then(onChanged)}
                      title="Remove Torrent"
                      className="p-2 rounded-xl hover:bg-slate-800 text-rose-400"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </div>
                </div>

                <div className="space-y-1">
                  <div className="h-2 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
                    <div
                      className="h-full bg-gradient-to-r from-cyan-500 to-emerald-500 transition-all duration-300"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                  <div className="flex flex-wrap justify-between text-xs text-slate-400 font-mono">
                    <span>
                      {pct.toFixed(1)}% &bull; {formatBytes(t.downloaded_bytes)} / {formatBytes(t.total_bytes)} (Pieces {t.completed_pieces}/{t.total_pieces})
                    </span>
                    <span>
                      &darr; {formatSpeed(t.download_bps)} &bull; &uarr; {formatSpeed(t.upload_bps)}
                    </span>
                  </div>
                </div>

                {t.files && t.files.length > 0 && (
                  <div className="pt-2 border-t border-slate-200 dark:border-slate-800/80 grid grid-cols-1 sm:grid-cols-2 gap-1.5 text-xs">
                    {t.files.map((f) => {
                      const nextSel = f.selected
                        ? t.files!.filter((x) => x.selected && x.index !== f.index).map((x) => x.index)
                        : [...t.files!.filter((x) => x.selected).map((x) => x.index), f.index];
                      return (
                        <button
                          key={f.index}
                          type="button"
                          onClick={() => api.updateTorrentFiles(t.id, nextSel).then(onChanged)}
                          className="flex items-center justify-between px-2.5 py-1.5 rounded-lg bg-slate-100/70 dark:bg-slate-950/60 hover:bg-slate-800/60 text-left"
                        >
                          <span className="inline-flex items-center gap-2 truncate">
                            {f.selected ? (
                              <CheckSquare className="w-3.5 h-3.5 text-cyan-400 shrink-0" />
                            ) : (
                              <Square className="w-3.5 h-3.5 text-slate-500 shrink-0" />
                            )}
                            <span className="truncate">{f.path}</span>
                          </span>
                          <span className="font-mono text-slate-500 ml-2 shrink-0">
                            {formatBytes(f.bytes_completed)}/{formatBytes(f.length)}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
};
