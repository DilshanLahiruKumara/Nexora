import React, { useEffect, useState } from 'react';
import { Gauge, Clock, Sliders, Sparkles, Save, RefreshCw, ShieldCheck, Layers, RotateCcw } from 'lucide-react';
import { api } from '../api';
import { UnitStyle, formatSpeed, getUnitStyle, setUnitStyle, unitLabel } from '../format';
import { getClipboardWatch, setClipboardWatch } from '../prefs';
import { BudgetMode, PoliteTelemetry, Recipe, RoutingStatus, Settings, UpdateStatus } from '../types';
import { RoutingModeCard } from './RoutingModeCard';
import { BrowserIntegrationCard } from './BrowserIntegrationCard';

interface Props {
  settings: Settings;
  recipes: Recipe[];
  polite: PoliteTelemetry | null;
  routingStatus?: RoutingStatus | null;
  updateStatus?: UpdateStatus | null;
  onSettingsSaved: (s: Settings) => void;
  onRecipesChanged: () => void;
  onUpdateChanged?: (u: UpdateStatus) => void;
  onOpenUpdateModal?: () => void;
}

const DEFAULT_FILE_TYPES = [
  '3GP', '7Z', 'AAC', 'AVI', 'BIN', 'BZ2', 'DMG', 'EXE', 'FLV', 'GZ',
  'IMG', 'ISO', 'M4A', 'M4V', 'MKV', 'MOV', 'MP3', 'MP4', 'MPEG', 'MPG',
  'MSI', 'OGG', 'PDF', 'PPT', 'PPTX', 'RAR', 'TAR', 'TGZ', 'WAV', 'WEBM',
  'WMV', 'ZIP',
];

const DEFAULT_EXCLUDED_SITES = [
  '*.update.microsoft.com',
  '*.windowsupdate.com',
  'download.windowsupdate.com',
];

export const SettingsRecipesView: React.FC<Props> = ({
  settings,
  recipes,
  polite,
  routingStatus,
  updateStatus,
  onSettingsSaved,
  onRecipesChanged,
  onUpdateChanged,
  onOpenUpdateModal,
}) => {
  const [draft, setDraft] = useState<Settings>(settings);
  // Display-only preference kept in this browser; applies immediately, without Save.
  const [units, setUnits] = useState<UnitStyle>(getUnitStyle);
  const [watchClipboard, setWatchClipboard] = useState(getClipboardWatch);
  const [saving, setSaving] = useState(false);
  const [savedNotice, setSavedNotice] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [fileTypesText, setFileTypesText] = useState(() =>
    (settings.capture_file_types?.length ? settings.capture_file_types : DEFAULT_FILE_TYPES).join(' ')
  );
  const [excludedSitesText, setExcludedSitesText] = useState(() =>
    (settings.excluded_sites?.length ? settings.excluded_sites : DEFAULT_EXCLUDED_SITES).join('\n')
  );

  useEffect(() => {
    setDraft((prev) => ({
      ...prev,
      routing_mode: settings.routing_mode,
      proxy_url: settings.proxy_url,
      proxy_username: settings.proxy_username,
      has_proxy_password: settings.has_proxy_password,
    }));
  }, [settings.routing_mode, settings.proxy_url, settings.proxy_username, settings.has_proxy_password]);

  // Keep quick controls in sync without resetting other edits in the form.
  useEffect(() => {
    setDraft((prev) => ({
      ...prev,
      global_limit_bps: settings.global_limit_bps,
      polite: { ...prev.polite, enabled: settings.polite.enabled },
    }));
  }, [settings.global_limit_bps, settings.polite.enabled]);

  const handleSave = async () => {
    setSaving(true);
    try {
      const parsedTypes = fileTypesText
        .split(/[\s,;]+/)
        .map((s) => s.trim().replace(/^\./, '').toUpperCase())
        .filter(Boolean);
      const parsedExcluded = excludedSitesText
        .split(/[\r\n,;]+/)
        .map((s) => s.trim().toLowerCase())
        .filter(Boolean);
      const saved = await api.saveSettings({
        ...draft,
        capture_file_types: parsedTypes,
        excluded_sites: parsedExcluded,
      });
      onSettingsSaved(saved);
      setSavedNotice(true);
      window.setTimeout(() => setSavedNotice(false), 2000);
    } finally {
      setSaving(false);
    }
  };

  const applyRecipeDefaults = async (r: Recipe) => {
    const next: Settings = {
      ...draft,
      // Built-in presets leave the folder choice alone.
      auto_categorize: r.builtin ? draft.auto_categorize : r.auto_categorize,
      max_conns_per_iface: r.max_conns_per_iface || draft.max_conns_per_iface,
      polite: { ...draft.polite, enabled: r.polite_mode },
      budget: {
        ...draft.budget,
        mode: r.budget_mode,
        tail_threshold_pct: r.tail_threshold_pct || 0.95,
        metered_cap_bytes: r.metered_cap_bytes || draft.budget.metered_cap_bytes,
      },
      schedule: r.scheduled_only
        ? {
            enabled: true,
            start_hhmm: r.schedule_start || '00:00',
            end_hhmm: r.schedule_end || '08:00',
          }
        : draft.schedule,
    };
    setDraft(next);
    const saved = await api.saveSettings(next);
    onSettingsSaved(saved);
    onRecipesChanged();
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold">Settings</h2>
          <p className="text-xs text-fg3">
            Download presets, speed limits, schedule, and browser behaviour
          </p>
        </div>
        <button
          type="button"
          onClick={handleSave}
          disabled={saving}
          className="inline-flex items-center gap-2 px-4 py-2 rounded-md bg-accent hover:bg-accent/90 text-white font-semibold text-sm"
        >
          <Save className="w-4 h-4" />
          {savedNotice ? 'Saved!' : saving ? 'Saving...' : 'Save Settings'}
        </button>
      </div>

      <RoutingModeCard
        settings={settings}
        routingStatus={routingStatus}
        onSettingsSaved={onSettingsSaved}
      />

      {/* Recipes Grid */}
      <div className="space-y-2.5">
        <h3 className="text-xs font-semibold text-fg3 flex items-center gap-1.5">
          <Sparkles className="w-4 h-4 text-accent" /> Download Presets
        </h3>
        <div className="divide-y divide-line">
          {recipes.map((r) => (
            <div
              key={r.id}
              className="flex flex-wrap items-center justify-between gap-2 py-2"
            >
              <div>
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold text-sm">{r.name}</span>
                  <span className="text-[11px] px-2 py-0.5 rounded bg-hover text-fg3">
                    {r.budget_mode === 'tail_rescue' ? 'Finish on mobile' : r.budget_mode === 'primary_only' ? 'Primary only' : 'All connections'}
                  </span>
                </div>
                <p className="text-xs text-fg3 mt-1">{r.description}</p>
              </div>
              <div className="flex items-center justify-between gap-3 text-[11px] text-fg2">
                <span>
                  {r.max_conns_per_iface} connections · Adaptive Limit {r.polite_mode ? 'on' : 'off'}
                  {r.scheduled_only ? ` • ${r.schedule_start}-${r.schedule_end}` : ''}
                </span>
                <button
                  type="button"
                  onClick={() => applyRecipeDefaults(r)}
                  className="px-3 py-1 rounded bg-accent/10 hover:bg-accent/10 text-accent font-semibold"
                >
                  Apply as Default
                </button>
              </div>
            </div>
          ))}
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-x-6">
        {/* Polite Mode Card */}
        <div className="tool-section space-y-4">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <Gauge className="w-5 h-5 text-warn" />
              <div>
                <h3 className="font-semibold text-sm">Adaptive Speed Limit</h3>
                <p className="text-xs text-fg3">
                  Slows downloads when your connection latency rises, then speeds back up
                </p>
              </div>
            </div>
            <input
              type="checkbox"
              checked={draft.polite.enabled}
              onChange={(e) =>
                setDraft({ ...draft, polite: { ...draft.polite, enabled: e.target.checked } })
              }
              className="w-4 h-4 accent-accent"
            />
          </div>

          {polite && (
            <div className="grid grid-cols-3 gap-2 text-xs border-y border-line py-2">
              <div>
                <div className="text-fg3">State</div>
                <div className="font-semibold capitalize">{polite.state}</div>
              </div>
              <div>
                <div className="text-fg3">Usual / current delay</div>
                <div className="font-mono">
                  {polite.baseline_rtt_ms.toFixed(1)} / {polite.current_rtt_ms.toFixed(1)} ms
                </div>
              </div>
              <div>
                <div className="text-fg3">Current limit</div>
                <div className="font-mono">
                  {polite.target_rate_bps > 0 ? formatSpeed(polite.target_rate_bps) : 'Unlimited'}
                </div>
              </div>
            </div>
          )}

          <div className="grid grid-cols-2 gap-3 text-xs">
            <div>
              <label className="block text-fg3 mb-1">Slow down after a rise of (ms)</label>
              <input
                type="number"
                min={5}
                value={draft.polite.spike_threshold_ms}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    polite: { ...draft.polite, spike_threshold_ms: Number(e.target.value) || 40 },
                  })
                }
                className="w-full px-3 py-1.5 rounded border border-line bg-surface font-mono"
              />
            </div>
            <div>
              <label className="block text-fg3 mb-1">Minimum Speed ({unitLabel('KB')}/s)</label>
              <input
                type="number"
                min={64}
                value={Math.round(draft.polite.min_rate_bps / 1024)}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    polite: {
                      ...draft.polite,
                      min_rate_bps: (Number(e.target.value) || 256) * 1024,
                    },
                  })
                }
                className="w-full px-3 py-1.5 rounded border border-line bg-surface font-mono"
              />
            </div>
          </div>
        </div>

        {/* Queue, Boost Budget & Scheduler Card */}
        <div className="tool-section space-y-4">
          <div className="flex items-center gap-2">
            <Sliders className="w-5 h-5 text-accent" />
            <h3 className="font-semibold text-sm">Downloads &amp; Schedule</h3>
          </div>

          <div className="grid grid-cols-2 gap-3 text-xs">
            <div className="col-span-2">
              <label className="block text-fg3 mb-1">Default Download Folder</label>
              <input
                type="text"
                value={draft.download_dir}
                onChange={(e) => setDraft({ ...draft, download_dir: e.target.value })}
                className="w-full px-3 py-1.5 rounded border border-line bg-surface font-mono"
              />
            </div>
            <div>
              <label className="block text-fg3 mb-1">Default Metered Data Use</label>
              <select
                value={draft.budget.mode}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    budget: { ...draft.budget, mode: e.target.value as BudgetMode },
                  })
                }
                className="w-full px-3 py-1.5 rounded border border-line bg-surface"
              >
                <option value="full_aggregate">Use all connections</option>
                <option value="tail_rescue">Finish on mobile after 95%</option>
                <option value="primary_only">Primary Only</option>
              </select>
            </div>
            <div>
              <label className="block text-fg3 mb-1">Simultaneous downloads</label>
              <input
                type="number"
                min={1}
                max={10}
                value={draft.max_concurrent_jobs}
                onChange={(e) =>
                  setDraft({ ...draft, max_concurrent_jobs: Number(e.target.value) || 3 })
                }
                className="w-full px-3 py-1.5 rounded border border-line bg-surface font-mono"
              />
            </div>
          </div>

          <div className="pt-2 border-t border-line space-y-2.5 text-xs">
            <div className="flex items-center justify-between">
              <span className="inline-flex items-center gap-1.5 font-medium">
                <Clock className="w-4 h-4 text-accent" /> Time-Window Scheduler
              </span>
              <input
                type="checkbox"
                checked={draft.schedule.enabled}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    schedule: { ...draft.schedule, enabled: e.target.checked },
                  })
                }
                className="w-4 h-4 accent-accent"
              />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <input
                type="time"
                value={draft.schedule.start_hhmm}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    schedule: { ...draft.schedule, start_hhmm: e.target.value },
                  })
                }
                className="px-3 py-1.5 rounded border border-line bg-surface font-mono"
              />
              <input
                type="time"
                value={draft.schedule.end_hhmm}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    schedule: { ...draft.schedule, end_hhmm: e.target.value },
                  })
                }
                className="px-3 py-1.5 rounded border border-line bg-surface font-mono"
              />
            </div>
            <label className="flex items-center justify-between gap-2 pt-1">
              <span>Size and speed units</span>
              <select
                value={units}
                onChange={(e) => {
                  const next = e.target.value as UnitStyle;
                  setUnitStyle(next);
                  setUnits(next);
                }}
                className="field"
              >
                <option value="standard">KB, MB, GB (Windows standard)</option>
                <option value="iec">KiB, MiB, GiB</option>
              </select>
            </label>
            <label className="flex items-center justify-between gap-2 cursor-pointer">
              <span>Detect download links from clipboard on window focus</span>
              <input
                type="checkbox"
                checked={watchClipboard}
                onChange={(e) => {
                  const next = e.target.checked;
                  setClipboardWatch(next);
                  setWatchClipboard(next);
                }}
                className="w-4 h-4 accent-accent"
              />
            </label>
            <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={draft.auto_categorize}
                  onChange={(e) => setDraft({ ...draft, auto_categorize: e.target.checked })}
                  className="w-4 h-4 accent-accent"
                />
                <span>
                  Organize into category subfolders
                  <span className="block text-[11px] text-fg3">
                    Off saves new files directly in the download folder.
                  </span>
                </span>
              </label>
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={Boolean(draft.confirm_browser_downloads)}
                  onChange={(e) =>
                    setDraft({ ...draft, confirm_browser_downloads: e.target.checked })
                  }
                  className="w-4 h-4 accent-accent"
                />
                Confirm Browser Downloads (Download Info Dialog)
              </label>
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={Boolean(draft.run_on_startup)}
                  onChange={(e) =>
                    setDraft({ ...draft, run_on_startup: e.target.checked })
                  }
                  className="w-4 h-4 accent-accent"
                />
                Run Nexora on Windows Startup
              </label>
              <select
                value={draft.post_queue_action}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    post_queue_action: e.target.value as Settings['post_queue_action'],
                    allow_power_actions: e.target.value !== 'none',
                  })
                }
                className="px-2.5 py-1 rounded border border-line bg-surface"
              >
                <option value="none">After Queue: Do Nothing</option>
                <option value="sleep">After Queue: Sleep PC</option>
                <option value="shutdown">After Queue: Shutdown PC (60s)</option>
              </select>
            </div>
          </div>
        </div>
      </div>

      {/* Popup & Browser Capture Rules Card */}
      <div className="tool-section space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 className="text-sm font-semibold flex items-center gap-2">
              <Layers className="w-4 h-4 text-accent" />
              Popup Workflow &amp; Browser Capture Rules
            </h3>
            <p className="text-xs text-fg3 mt-0.5">
              Control pop-up windows, and sync captured file types and excluded sites to browser extensions.
            </p>
          </div>
          <button
            type="button"
            onClick={handleSave}
            disabled={saving}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md bg-accent hover:bg-accent/90 text-white text-xs font-semibold"
          >
            <Save className="w-3.5 h-3.5" />
            {savedNotice ? 'Rules Synced!' : 'Save Rules'}
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-xs">
          <label className="flex items-center justify-between p-3 rounded-md border border-line bg-surface cursor-pointer">
            <span>Capture Info Dialog</span>
            <input
              type="checkbox"
              checked={draft.confirm_browser_downloads !== false}
              onChange={(e) => setDraft({ ...draft, confirm_browser_downloads: e.target.checked })}
              className="w-4 h-4 accent-accent"
            />
          </label>
          <label className="flex items-center justify-between p-3 rounded-md border border-line bg-surface cursor-pointer">
            <span>Download Progress Window</span>
            <input
              type="checkbox"
              checked={draft.show_transfer_popup !== false}
              onChange={(e) => setDraft({ ...draft, show_transfer_popup: e.target.checked })}
              className="w-4 h-4 accent-accent"
            />
          </label>
          <label className="flex items-center justify-between p-3 rounded-md border border-line bg-surface cursor-pointer">
            <span>Download Complete Popup</span>
            <input
              type="checkbox"
              checked={draft.show_complete_popup !== false}
              onChange={(e) => setDraft({ ...draft, show_complete_popup: e.target.checked })}
              className="w-4 h-4 accent-accent"
            />
          </label>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-4 text-xs">
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <label className="text-fg3 font-medium">Auto-Captured File Types</label>
              <button
                type="button"
                onClick={() => setFileTypesText(DEFAULT_FILE_TYPES.join(' '))}
                className="inline-flex items-center gap-1 text-[11px] text-accent hover:underline"
              >
                <RotateCcw className="w-3 h-3" /> Reset Defaults
              </button>
            </div>
            <textarea
              rows={3}
              value={fileTypesText}
              onChange={(e) => setFileTypesText(e.target.value)}
              className="w-full p-2.5 rounded-md border border-line bg-surface font-mono text-[11px]"
              placeholder="EXE ZIP MP4 MKV ISO ..."
            />
          </div>

          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <label className="text-fg3 font-medium">Excluded Sites (Wildcards)</label>
              <button
                type="button"
                onClick={() => setExcludedSitesText(DEFAULT_EXCLUDED_SITES.join('\n'))}
                className="inline-flex items-center gap-1 text-[11px] text-accent hover:underline"
              >
                <RotateCcw className="w-3 h-3" /> Reset Defaults
              </button>
            </div>
            <textarea
              rows={3}
              value={excludedSitesText}
              onChange={(e) => setExcludedSitesText(e.target.value)}
              className="w-full p-2.5 rounded-md border border-line bg-surface font-mono text-[11px]"
              placeholder="*.windowsupdate.com"
            />
          </div>
        </div>
      </div>

      {/* App Updates & Version Card */}
      <div className="tool-section space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 className="text-sm font-semibold flex items-center gap-2">
              <ShieldCheck className="w-4 h-4 text-accent" />
              App Updates & Version
            </h3>
            <p className="text-xs text-fg3 mt-0.5">
              Nexora checks downloaded updates against the checksum published on GitHub.
            </p>
          </div>
          <div className="flex items-center gap-2 text-xs">
            <span className="font-mono px-2.5 py-1 rounded bg-accent/10 text-accent font-semibold">
              {updateStatus?.current_version ? `v${updateStatus.current_version} (${updateStatus.install_kind})` : 'Unknown'}
            </span>
            {updateStatus?.update_available && onOpenUpdateModal && (
              <button
                type="button"
                onClick={onOpenUpdateModal}
                className="px-3 py-1.5 rounded-md bg-ok hover:bg-ok text-white font-semibold"
              >
                Update v{updateStatus.latest_version} Ready
              </button>
            )}
            <button
              type="button"
              disabled={checkingUpdate}
              onClick={async () => {
                setCheckingUpdate(true);
                try {
                  const res = await api.checkUpdate();
                  onUpdateChanged?.(res);
                  if (res.update_available) onOpenUpdateModal?.();
                } catch {
                  onOpenUpdateModal?.();
                } finally {
                  setCheckingUpdate(false);
                }
              }}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-line hover:bg-hover font-semibold disabled:opacity-50"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${checkingUpdate ? 'animate-spin' : ''}`} />
              Check for Updates
            </button>
          </div>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 pt-2 border-t border-line text-xs">
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={draft.auto_check_updates !== false}
              onChange={(e) => setDraft({ ...draft, auto_check_updates: e.target.checked })}
              className="w-4 h-4 accent-accent"
            />
            Automatically check GitHub Releases for verified updates every 12h
          </label>
          <span className="text-fg3 font-mono text-[11px]">
            {updateStatus?.last_checked_at
              ? `Last checked: ${new Date(updateStatus.last_checked_at).toLocaleString()}`
              : 'Not checked yet this session'}
          </span>
        </div>
      </div>

      {/* Universal 7-Browser Integration Card */}
      <BrowserIntegrationCard />
    </div>
  );
};
