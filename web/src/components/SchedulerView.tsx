import React, { useEffect, useState } from 'react';
import { ArrowDown, ArrowUp, CalendarClock, Plus, Save, Trash2 } from 'lucide-react';
import { api } from '../api';
import { DownloadQueue, Job } from '../types';

interface Props {
  queues: DownloadQueue[];
  jobs: Job[];
  onChanged: () => void;
}

const DAY_LABELS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];

export const SchedulerView: React.FC<Props> = ({ queues, jobs, onChanged }) => {
  const [selectedId, setSelectedId] = useState('main');
  const [draft, setDraft] = useState<DownloadQueue | null>(null);
  const [newQueueName, setNewQueueName] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    const found = queues.find((q) => q.id === selectedId) || queues[0] || null;
    if (found) setDraft({ ...found, days: found.days ? [...found.days] : [0, 1, 2, 3, 4, 5, 6] });
  }, [selectedId, queues]);

  const queueJobs = jobs
    .filter((j) => (j.queue_id || 'main') === selectedId && j.status !== 'completed')
    .sort((a, b) => b.priority - a.priority || a.created_at - b.created_at);

  const toggleDay = (d: number) => {
    if (!draft) return;
    const cur = new Set(draft.days || []);
    if (cur.has(d)) cur.delete(d);
    else cur.add(d);
    setDraft({ ...draft, days: Array.from(cur).sort((a, b) => a - b) });
  };

  const handleSave = async () => {
    if (!draft) return;
    setSaving(true);
    try {
      await api.saveQueue(draft);
      onChanged();
    } finally {
      setSaving(false);
    }
  };

  const handleCreateQueue = async () => {
    const clean = newQueueName.trim();
    if (!clean) return;
    const created = await api.saveQueue({
      id: clean.toLowerCase().replace(/\s+/g, '-'),
      name: clean,
      builtin: false,
      enabled: true,
      window_enabled: true,
      days: [0, 1, 2, 3, 4, 5, 6],
      start_hhmm: '00:00',
      stop_hhmm: '08:00',
      max_concurrent: 2,
      max_retries: 3,
      periodic_check_min: 5,
      post_action: 'none',
    });
    setNewQueueName('');
    setSelectedId(created.id);
    onChanged();
  };

  const moveJob = async (idx: number, dir: -1 | 1) => {
    const next = [...queueJobs];
    const target = idx + dir;
    if (target < 0 || target >= next.length) return;
    const tmp = next[idx];
    next[idx] = next[target];
    next[target] = tmp;
    await api.reorderQueue(
      selectedId,
      next.map((j) => j.id)
    );
    onChanged();
  };

  return (
    <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
      {/* Queues List */}
      <div className="lg:col-span-4 rounded-2xl border border-line bg-surface p-4 space-y-3">
        <div className="flex items-center gap-2 text-sm font-semibold">
          <CalendarClock className="w-4 h-4 text-accent" />
          <span>Download Queues</span>
        </div>

        <div className="space-y-1.5">
          {queues.map((q) => {
            const count = jobs.filter((j) => (j.queue_id || 'main') === q.id && j.status !== 'completed').length;
            return (
              <div
                key={q.id}
                className={`flex items-center justify-between px-3 py-2 rounded-xl text-xs cursor-pointer transition ${
                  q.id === selectedId
                    ? 'bg-accent/10 text-accent border border-accent/30 font-semibold'
                    : 'hover:bg-hover'
                }`}
                onClick={() => setSelectedId(q.id)}
              >
                <span>
                  {q.name} {!q.enabled && <span className="text-fg3">(Paused)</span>}
                </span>
                <span className="px-1.5 py-0.5 rounded bg-hover font-mono text-fg2">
                  {count}
                </span>
              </div>
            );
          })}
        </div>

        <div className="flex gap-1.5 pt-2 border-t border-line text-xs">
          <input
            type="text"
            value={newQueueName}
            onChange={(e) => setNewQueueName(e.target.value)}
            placeholder="New queue name..."
            className="flex-1 px-2.5 py-1.5 rounded-lg border border-line bg-surface"
          />
          <button
            type="button"
            onClick={handleCreateQueue}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-accent text-white font-semibold"
          >
            <Plus className="w-3.5 h-3.5" /> Add
          </button>
        </div>
      </div>

      {/* Queue Schedule & Ordering */}
      <div className="lg:col-span-8 space-y-4">
        {draft && (
          <div className="rounded-2xl border border-line bg-surface p-5 space-y-4 text-xs">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">{draft.name} Schedule &amp; Rules</h3>
              <div className="flex items-center gap-2">
                {!draft.builtin && (
                  <button
                    type="button"
                    onClick={() => api.deleteQueue(draft.id).then(onChanged)}
                    className="inline-flex items-center gap-1 px-3 py-1.5 rounded-xl border border-bad/30 text-bad hover:bg-bad/10"
                  >
                    <Trash2 className="w-3.5 h-3.5" /> Delete
                  </button>
                )}
                <button
                  type="button"
                  disabled={saving}
                  onClick={handleSave}
                  className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-accent hover:bg-accent/90 text-white font-semibold"
                >
                  <Save className="w-3.5 h-3.5" />
                  {saving ? 'Saving...' : 'Save Queue'}
                </button>
              </div>
            </div>

            <div className="flex flex-wrap gap-6">
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={draft.enabled}
                  onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })}
                  className="rounded border-line text-accent"
                />
                <span>Queue Enabled</span>
              </label>
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  checked={draft.window_enabled}
                  onChange={(e) => setDraft({ ...draft, window_enabled: e.target.checked })}
                  className="rounded border-line text-accent"
                />
                <span>Enforce Day &amp; Time Schedule</span>
              </label>
            </div>

            {/* Interactive Sun-Sat Day Pills */}
            <div className="space-y-1.5">
              <label className="block text-fg3 font-medium">Active Days</label>
              <div className="flex flex-wrap gap-1.5">
                {DAY_LABELS.map((lbl, idx) => {
                  const active = (draft.days || []).includes(idx);
                  return (
                    <button
                      key={lbl}
                      type="button"
                      onClick={() => toggleDay(idx)}
                      className={`px-3 py-1.5 rounded-lg font-medium border transition ${
                        active
                          ? 'bg-accent text-white border-accent font-semibold'
                          : 'bg-surface border-line text-fg3'
                      }`}
                    >
                      {lbl}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
              <div className="space-y-1">
                <label className="block text-fg3">Start Time</label>
                <input
                  type="time"
                  value={draft.start_hhmm}
                  onChange={(e) => setDraft({ ...draft, start_hhmm: e.target.value })}
                  className="w-full px-2.5 py-1.5 rounded-lg border border-line bg-surface font-mono"
                />
              </div>
              <div className="space-y-1">
                <label className="block text-fg3">Stop Time</label>
                <input
                  type="time"
                  value={draft.stop_hhmm}
                  onChange={(e) => setDraft({ ...draft, stop_hhmm: e.target.value })}
                  className="w-full px-2.5 py-1.5 rounded-lg border border-line bg-surface font-mono"
                />
              </div>
              <div className="space-y-1">
                <label className="block text-fg3">Files Simultaneously</label>
                <input
                  type="number"
                  min={1}
                  max={10}
                  value={draft.max_concurrent}
                  onChange={(e) => setDraft({ ...draft, max_concurrent: Number(e.target.value) })}
                  className="w-full px-2.5 py-1.5 rounded-lg border border-line bg-surface font-mono"
                />
              </div>
              <div className="space-y-1">
                <label className="block text-fg3">Retries On Failure</label>
                <input
                  type="number"
                  min={0}
                  max={20}
                  value={draft.max_retries}
                  onChange={(e) => setDraft({ ...draft, max_retries: Number(e.target.value) })}
                  className="w-full px-2.5 py-1.5 rounded-lg border border-line bg-surface font-mono"
                />
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div className="space-y-1">
                <label className="block text-fg3">Periodic Queue Check (minutes)</label>
                <input
                  type="number"
                  min={0}
                  value={draft.periodic_check_min}
                  onChange={(e) => setDraft({ ...draft, periodic_check_min: Number(e.target.value) })}
                  className="w-full px-2.5 py-1.5 rounded-lg border border-line bg-surface font-mono"
                />
              </div>
              <div className="space-y-1">
                <label className="block text-fg3">When Queue Finishes</label>
                <select
                  value={draft.post_action}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      post_action: e.target.value as DownloadQueue['post_action'],
                    })
                  }
                  className="w-full px-2.5 py-1.5 rounded-lg border border-line bg-surface"
                >
                  <option value="none">Do Nothing</option>
                  <option value="exit_daemon">Exit Nexora</option>
                  <option value="sleep">Sleep PC</option>
                  <option value="shutdown">Shutdown PC (Opt-in)</option>
                </select>
              </div>
            </div>
          </div>
        )}

        {/* Queue Job Ordering */}
        <div className="rounded-2xl border border-line bg-surface p-4 space-y-2 text-xs">
          <div className="font-semibold text-sm">Queued Order ({queueJobs.length})</div>
          {queueJobs.length === 0 ? (
            <div className="text-fg3 py-4 text-center">No active or queued items in this queue.</div>
          ) : (
            <div className="space-y-1.5">
              {queueJobs.map((j, idx) => (
                <div
                  key={j.id}
                  className="flex items-center justify-between gap-2 px-3 py-2 rounded-xl bg-surface border border-line"
                >
                  <div className="truncate">
                    <span className="text-fg3 font-mono mr-2">#{idx + 1}</span>
                    <span className="font-medium">{j.filename}</span>
                    <span className="ml-2 text-fg3 capitalize">({j.status})</span>
                  </div>
                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      disabled={idx === 0}
                      onClick={() => moveJob(idx, -1)}
                      className="p-1 rounded hover:bg-hover disabled:opacity-30"
                    >
                      <ArrowUp className="w-3.5 h-3.5" />
                    </button>
                    <button
                      type="button"
                      disabled={idx === queueJobs.length - 1}
                      onClick={() => moveJob(idx, 1)}
                      className="p-1 rounded hover:bg-hover disabled:opacity-30"
                    >
                      <ArrowDown className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
