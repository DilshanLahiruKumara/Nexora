import React, { useEffect, useRef, useState } from 'react';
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

/** A magnet link or .torrent file handed over by drag-and-drop or the clipboard. */
export interface TorrentIntake {
  magnet?: string;
  file?: File;
}

interface Props {
  intake?: TorrentIntake | null;
  onCancel?: () => void;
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
  intake,
  onCancel,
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

  const probeId = useRef(0);

  const inspect = async (magnet: string, base64 = '') => {
    const id = ++probeId.current;
    setError('');
    try {
      const info = await api.probeTorrent({
        magnet_or_path: base64 ? undefined : magnet.trim(),
        torrent_base64: base64 || undefined,
      });
      if (id !== probeId.current) return;
      setProbeInfo(info);
      setSelectedFiles((info.files || []).map((f) => f.index));
    } catch (e) {
      if (id === probeId.current) setError(e instanceof Error ? e.message : 'Could not inspect the torrent.');
    }
  };

  const handleFileUpload = (file: File) => {
    const id = ++probeId.current;
    setProbeInfo(null);
    setSelectedFiles([]);
    setTorrentB64('');
    setMagnetInput('');
    const reader = new FileReader();
    reader.onerror = () => {
      if (id === probeId.current) setError('Could not read the torrent file.');
    };
    reader.onload = () => {
      if (id !== probeId.current) return;
      const b64 = String(reader.result || '').split(',')[1];
      if (!b64) return setError('The torrent file is empty.');
      setTorrentB64(b64);
      setMagnetInput(file.name);
      void inspect('', b64);
    };
    reader.readAsDataURL(file);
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
      probeId.current++;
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

  useEffect(() => {
    if (!intake) return;

    if (intake.file) {
      handleFileUpload(intake.file);
      return;
    }
    const magnet = intake.magnet || '';
    setMagnetInput(magnet);
    setTorrentB64('');
    setProbeInfo(null);
    setSelectedFiles([]);
    setError('');
    void inspect(magnet);
  }, [intake]);

  const toggleProbeFile = (idx: number) => {
    setSelectedFiles((prev) =>
      prev.includes(idx) ? prev.filter((x) => x !== idx) : [...prev, idx]
    );
  };

  const form = (
      <form
        onSubmit={handleAdd}
        className="space-y-4"
      >
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <Magnet className="w-5 h-5 text-accent" />
            <div>
              <h2 className="text-sm font-semibold">{intake ? 'Add torrent' : 'Torrents'}</h2>
              <p className="text-xs text-fg3">
                Uses only the adapter you choose and pauses if it drops, so traffic never moves to a metered connection.
              </p>
            </div>
          </div>

          <label className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-line text-xs font-medium cursor-pointer hover:bg-hover">
            <Upload className="w-3.5 h-3.5 text-accent" />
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
            autoFocus={Boolean(intake)}
            value={magnetInput}
            onChange={(e) => {
              probeId.current++;
              setMagnetInput(e.target.value);
              setTorrentB64('');
              setProbeInfo(null);
              setSelectedFiles([]);
            }}
            placeholder="Paste magnet:?xt=urn:btih:... or upload a .torrent file"
            className="flex-1 min-w-[260px] px-3.5 py-2 rounded-md border border-line bg-surface text-sm focus:outline-none focus:ring-2 focus:ring-accent"
          />
          <button
            type="button"
            disabled={!magnetInput.trim() || busy}
            onClick={() => inspect(magnetInput, torrentB64)}
            className="px-3.5 py-2 rounded-md border border-line text-xs font-medium hover:bg-hover"
          >
            Inspect
          </button>
          <button
            type="submit"
            disabled={busy || (!magnetInput.trim() && !torrentB64)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-md bg-accent hover:bg-accent/90 disabled:opacity-50 text-white font-semibold text-sm"
          >
            <Download className="w-4 h-4" />
            {busy ? 'Starting...' : 'Add Torrent'}
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-xs">
          <div className="space-y-1">
            <label className="block text-fg3 font-medium">Unmetered connection</label>
            <select
              value={interfaceId}
              onChange={(e) => setInterfaceId(e.target.value)}
              className="w-full px-3 py-2 rounded-md border border-line bg-surface"
            >
              <option value="">Choose automatically</option>
              {unlimitedIfaces.map((i) => (
                <option key={i.stable_id} value={i.stable_id}>
                  {i.interface.friendly_name} ({i.interface.local_ipv4})
                </option>
              ))}
            </select>
          </div>

          <div className="space-y-1">
            <label className="block text-fg3 font-medium">Seed Ratio Cap</label>
            <input
              type="number"
              min={0}
              step={0.1}
              value={seedRatio}
              onChange={(e) => setSeedRatio(Number(e.target.value))}
              className="w-full px-3 py-2 rounded-md border border-line bg-surface font-mono"
            />
          </div>

          <label className="flex items-center gap-2 pt-5 cursor-pointer select-none">
            <input
              type="checkbox"
              checked={autoStopSeeding}
              onChange={(e) => setAutoStopSeeding(e.target.checked)}
              className="rounded border-line text-accent"
            />
            <span>Auto-stop seeding at completion / cap</span>
          </label>
        </div>

        {probeInfo && probeInfo.files && probeInfo.files.length > 0 && (
          <div className="border-t border-line pt-3 space-y-2 text-xs">
            <div className="font-semibold flex items-center justify-between">
              <span>Select Files in &ldquo;{probeInfo.name}&rdquo; ({formatBytes(probeInfo.total_bytes)})</span>
              <span className="text-fg3">{selectedFiles.length} / {probeInfo.files.length} selected</span>
            </div>
            <div className="max-h-40 overflow-y-auto space-y-1">
              {probeInfo.files.map((f) => {
                const checked = selectedFiles.includes(f.index);
                return (
                  <button
                    key={f.index}
                    type="button"
                    onClick={() => toggleProbeFile(f.index)}
                    className="w-full flex items-center justify-between px-2.5 py-1.5 rounded hover:bg-hover text-left"
                  >
                    <span className="inline-flex items-center gap-2 truncate">
                      {checked ? <CheckSquare className="w-3.5 h-3.5 text-accent" /> : <Square className="w-3.5 h-3.5 text-fg3" />}
                      <span className="truncate">{f.path}</span>
                    </span>
                    <span className="font-mono text-fg3 shrink-0 ml-2">{formatBytes(f.length)}</span>
                  </button>
                );
              })}
            </div>
          </div>
        )}

        {error && (
          <div className="rounded-md border border-bad/30 bg-bad/10 p-3 text-xs text-bad">
            {error}
          </div>
        )}
        {intake && (
          <div className="flex justify-end border-t border-line pt-2">
            <button type="button" className="btn btn-outline" onClick={onCancel}>Cancel</button>
          </div>
        )}
      </form>
  );
  if (intake) return form;
  return (
    <div className="space-y-5">
      {form}
      {/* Active & Saved Torrents List */}
      <div className="space-y-3">
        {torrents.length === 0 ? (
          <div className="border-t border-line py-10 text-center text-xs text-fg3">
            No torrents queued yet. Paste a magnet link or upload a <code>.torrent</code> file above.
          </div>
        ) : (
          torrents.map((t) => {
            const pct = t.total_bytes > 0 ? Math.min(100, (t.downloaded_bytes / t.total_bytes) * 100) : 0;
            return (
              <div
                key={t.id}
                className="tool-section space-y-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold text-sm truncate">{t.name}</span>
                      <span className="text-[11px] px-2 py-0.5 rounded bg-accent/10 text-accent border border-accent/30 capitalize">
                        {t.status.replace('_', ' ')}
                      </span>
                      {t.kill_switch_tripped ? (
                        <span className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded bg-bad/10 text-bad border border-bad/30">
                          <ShieldAlert className="w-3 h-3" />
                          Kill-Switch Tripped
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded bg-ok/10 text-ok border border-ok/30">
                          <ShieldCheck className="w-3 h-3" />
                          Kill-Switch Armed ({t.bound_iface_name})
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-fg3 font-mono">
                      Hash: {t.info_hash} &bull; Peers: {t.peers_connected} (Seeders: {t.seeders}, Leechers: {t.leechers}) &bull; Ratio: {t.share_ratio.toFixed(2)}
                    </div>
                  </div>

                  <div className="flex items-center gap-1.5">
                    {t.status === 'downloading' || t.status === 'seeding' ? (
                      <button
                        type="button"
                        onClick={() => api.torrentAction(t.id, 'pause').then(onChanged)}
                        title="Pause"
                        className="p-2 rounded-md hover:bg-hover text-warn"
                      >
                        <Pause className="w-4 h-4" />
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => api.torrentAction(t.id, 'resume').then(onChanged)}
                        title="Resume"
                        className="p-2 rounded-md hover:bg-hover text-ok"
                      >
                        <Play className="w-4 h-4" />
                      </button>
                    )}
                    {t.status === 'seeding' && (
                      <button
                        type="button"
                        onClick={() => api.torrentAction(t.id, 'stop-seeding').then(onChanged)}
                        title="Stop Seeding"
                        className="p-2 rounded-md hover:bg-hover text-accent"
                      >
                        <StopCircle className="w-4 h-4" />
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => api.deleteTorrent(t.id, false).then(onChanged)}
                      title="Remove Torrent"
                      className="p-2 rounded-md hover:bg-hover text-bad"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </div>
                </div>

                <div className="space-y-1">
                  <div className="h-2 w-full rounded-full bg-hover overflow-hidden">
                    <div
                      className="h-full bg-accent"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                  <div className="flex flex-wrap justify-between text-xs text-fg3 font-mono">
                    <span>
                      {pct.toFixed(1)}% &bull; {formatBytes(t.downloaded_bytes)} / {formatBytes(t.total_bytes)} (Pieces {t.completed_pieces}/{t.total_pieces})
                    </span>
                    <span>
                      &darr; {formatSpeed(t.download_bps)} &bull; &uarr; {formatSpeed(t.upload_bps)}
                    </span>
                  </div>
                </div>

                {t.files && t.files.length > 0 && (
                  <div className="pt-2 border-t border-line grid grid-cols-1 sm:grid-cols-2 gap-1.5 text-xs">
                    {t.files.map((f) => {
                      const nextSel = f.selected
                        ? t.files!.filter((x) => x.selected && x.index !== f.index).map((x) => x.index)
                        : [...t.files!.filter((x) => x.selected).map((x) => x.index), f.index];
                      return (
                        <button
                          key={f.index}
                          type="button"
                          onClick={() => api.updateTorrentFiles(t.id, nextSel).then(onChanged)}
                          className="flex items-center justify-between px-2.5 py-1.5 rounded bg-surface hover:bg-hover text-left"
                        >
                          <span className="inline-flex items-center gap-2 truncate">
                            {f.selected ? (
                              <CheckSquare className="w-3.5 h-3.5 text-accent shrink-0" />
                            ) : (
                              <Square className="w-3.5 h-3.5 text-fg3 shrink-0" />
                            )}
                            <span className="truncate">{f.path}</span>
                          </span>
                          <span className="font-mono text-fg3 ml-2 shrink-0">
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
