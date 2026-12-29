import React, { useState } from 'react';
import {
  AlertCircle,
  ArrowDownCircle,
  CalendarClock,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Film,
  Inbox,
  Magnet,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Settings as SettingsIcon,
  Zap,
} from 'lucide-react';
import { CategoryNavIcon } from '../downloadHelpers';
import { StatusFilter } from '../jobStatus';
import { CategoryRule } from '../types';

export type NavTab = 'downloads' | 'media' | 'torrents' | 'interfaces' | 'scheduler' | 'settings';

interface Props {
  collapsed: boolean;
  onToggleCollapsed: () => void;
  tab: NavTab;
  onTab: (tab: NavTab) => void;
  filter: StatusFilter;
  onFilter: (filter: StatusFilter) => void;
  counts: Record<StatusFilter, number>;
  categories: CategoryRule[];
  categoryCounts: Record<string, number>;
  category: string;
  onCategory: (name: string) => void;
  onAddCategory: (name: string, extensions: string[]) => Promise<void>;
  toolCounts: Partial<Record<NavTab, number>>;
}

const STATUS_ITEMS = [
  { id: 'all', label: 'All', icon: Inbox },
  { id: 'active', label: 'Active', icon: ArrowDownCircle },
  { id: 'queued', label: 'Queued', icon: Clock },
  { id: 'completed', label: 'Completed', icon: CheckCircle2 },
  { id: 'failed', label: 'Failed', icon: AlertCircle },
] as const;

const TOOL_ITEMS = [
  { id: 'media', label: 'Media', icon: Film },
  { id: 'torrents', label: 'Torrents', icon: Magnet },
  { id: 'interfaces', label: 'Network', icon: Network },
  { id: 'scheduler', label: 'Scheduler', icon: CalendarClock },
  { id: 'settings', label: 'Settings', icon: SettingsIcon },
] as const;

export const Sidebar: React.FC<Props> = (p) => {
  const [categoriesOpen, setCategoriesOpen] = useState(true);
  const [adding, setAdding] = useState(false);
  const [name, setName] = useState('');
  const [extensions, setExtensions] = useState('');

  const item = (
    key: string,
    label: string,
    icon: React.ReactNode,
    selected: boolean,
    onClick: () => void,
    count?: number
  ) => (
    <button
      key={key}
      type="button"
      onClick={onClick}
      title={label}
      aria-current={selected ? 'page' : undefined}
      className={`relative flex h-7 w-full items-center gap-2 rounded px-2 text-xs ${
        selected ? 'bg-accent/10 font-medium text-fg' : 'text-fg2 hover:bg-hover hover:text-fg'
      } ${p.collapsed ? 'justify-center' : ''}`}
    >
      {selected && <span className="absolute inset-y-1 left-0 w-0.5 bg-accent" />}
      {icon}
      {!p.collapsed && (
        <>
          <span className="min-w-0 flex-1 truncate text-left">{label}</span>
          {count !== undefined && <span className="text-[11px] text-fg3">{count}</span>}
        </>
      )}
    </button>
  );

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    await p.onAddCategory(
      name.trim(),
      extensions
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean)
    );
    setName('');
    setExtensions('');
    setAdding(false);
  };

  const onDownloads = p.tab === 'downloads';

  return (
    <aside
      className={`flex shrink-0 flex-col border-r border-line bg-sidebar ${p.collapsed ? 'w-12' : 'w-[184px]'}`}
    >
      <div
        className={`flex h-11 shrink-0 items-center gap-2 border-b border-line ${
          p.collapsed ? 'justify-center' : 'px-3'
        }`}
      >
        {!p.collapsed && (
          <>
            <Zap className="h-4 w-4 text-accent" />
            <span className="flex-1 text-sm font-semibold">Nexora</span>
          </>
        )}
        <button
          type="button"
          className="icon-btn"
          onClick={p.onToggleCollapsed}
          title={p.collapsed ? 'Expand sidebar' : 'Collapse sidebar'}
        >
          {p.collapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
        </button>
      </div>

      <nav className="min-h-0 flex-1 space-y-3 overflow-y-auto p-1.5">
        <div className="space-y-px">
          {STATUS_ITEMS.map((s) =>
            item(
              s.id,
              s.label,
              <s.icon className="h-4 w-4 shrink-0" />,
              onDownloads && p.filter === s.id,
              () => {
                p.onTab('downloads');
                p.onFilter(s.id);
              },
              p.counts[s.id]
            )
          )}
        </div>

        <div className="space-y-px border-t border-line pt-2">
          {!p.collapsed && (
            <button
              type="button"
              onClick={() => setCategoriesOpen((v) => !v)}
              aria-expanded={categoriesOpen}
              className="flex h-6 w-full items-center justify-between rounded px-2 text-[11px] font-semibold text-fg3 hover:text-fg"
            >
              Categories
              {categoriesOpen ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
            </button>
          )}
          {(categoriesOpen || p.collapsed) &&
            p.categories.map((c) => {
              const selected = onDownloads && p.category.toLowerCase() === c.name.toLowerCase();
              return item(
                c.id,
                c.name,
                <CategoryNavIcon id={c.name} className="h-4 w-4 shrink-0" />,
                selected,
                () => {
                  p.onTab('downloads');
                  p.onCategory(selected ? 'all' : c.name);
                },
                p.categoryCounts[c.name.toLowerCase()] || 0
              );
            })}
          {categoriesOpen && !p.collapsed && (
            <>
              {item('new-category', 'New category', <Plus className="h-4 w-4 shrink-0" />, false, () =>
                setAdding((v) => !v)
              )}
              {adding && (
                <form onSubmit={submit} className="space-y-1 px-1 py-1">
                  <input
                    required
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Name (e.g. ISOs)"
                    className="field w-full"
                  />
                  <input
                    value={extensions}
                    onChange={(e) => setExtensions(e.target.value)}
                    placeholder=".iso, .img"
                    className="field w-full"
                  />
                  <button type="submit" className="btn btn-outline w-full">
                    Create
                  </button>
                </form>
              )}
            </>
          )}
        </div>

        <div className="space-y-px border-t border-line pt-2">
          {TOOL_ITEMS.map((t) =>
            item(
              t.id,
              t.label,
              <t.icon className="h-4 w-4 shrink-0" />,
              p.tab === t.id,
              () => p.onTab(t.id),
              p.toolCounts[t.id] || undefined
            )
          )}
        </div>
      </nav>
    </aside>
  );
};
