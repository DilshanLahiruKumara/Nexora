import React from 'react';
import {
  FolderOpen,
  LayoutList,
  Moon,
  PanelBottom,
  Pause,
  Play,
  Plus,
  RotateCcw,
  Rows3,
  Search,
  Sun,
  Trash2,
  X,
} from 'lucide-react';

export type ViewMode = 'table' | 'cards';

interface Action {
  enabled: boolean;
  run: () => void;
}

interface Props {
  dark: boolean;
  onToggleTheme: () => void;
  onAdd: () => void;
  /** Download actions; omitted on the tool pages. */
  downloads?: {
    selectedCount: number;
    resume: Action;
    pause: Action;
    retry: Action;
    showInFolder: Action;
    remove: Action;
    clearFailed: Action;
    search: string;
    onSearch: (value: string) => void;
    view: ViewMode;
    onView: (view: ViewMode) => void;
    inspectorOpen: boolean;
    onToggleInspector: () => void;
  };
}

const ActionButton: React.FC<{ action: Action; label: string; icon: React.ReactNode }> = ({
  action,
  label,
  icon,
}) => (
  <button type="button" className="btn" disabled={!action.enabled} onClick={action.run} title={label}>
    {icon}
    <span className="hidden xl:inline">{label}</span>
  </button>
);

export const CommandBar: React.FC<Props> = ({ dark, onToggleTheme, onAdd, downloads: d }) => (
  <div className="flex h-11 shrink-0 items-center gap-1 border-b border-line bg-surface px-2">
    <button type="button" className="btn btn-primary" onClick={onAdd} title="Add URL (Ctrl+N)">
      <Plus className="h-3.5 w-3.5" />
      Add URL
    </button>

    {d && (
      <>
        <div className="mx-1 h-5 w-px bg-line" />
        {/* With nothing selected, Resume and Pause act on every download. */}
        <ActionButton
          action={d.resume}
          label={d.selectedCount ? 'Resume' : 'Resume all'}
          icon={<Play className="h-3.5 w-3.5" />}
        />
        <ActionButton
          action={d.pause}
          label={d.selectedCount ? 'Pause' : 'Pause all'}
          icon={<Pause className="h-3.5 w-3.5" />}
        />
        {d.selectedCount > 0 && (
          <>
            <ActionButton action={d.retry} label="Retry" icon={<RotateCcw className="h-3.5 w-3.5" />} />
            <ActionButton
              action={d.showInFolder}
              label="Show in Folder"
              icon={<FolderOpen className="h-3.5 w-3.5" />}
            />
            <ActionButton action={d.remove} label="Remove" icon={<Trash2 className="h-3.5 w-3.5" />} />
            <span className="hidden whitespace-nowrap px-1 text-xs text-fg3 xl:inline">
              {d.selectedCount} selected
            </span>
          </>
        )}
        {d.selectedCount === 0 && d.clearFailed.enabled && (
          <ActionButton
            action={d.clearFailed}
            label="Clear failed"
            icon={<Trash2 className="h-3.5 w-3.5" />}
          />
        )}
      </>
    )}

    <div className="ml-auto flex min-w-0 items-center gap-1">
      {d && (
        <>
          <div className="relative min-w-0">
            <Search className="pointer-events-none absolute left-2 top-1.5 h-4 w-4 text-fg3" />
            <input
              id="download-search"
              type="text"
              value={d.search}
              onChange={(e) => d.onSearch(e.target.value)}
              placeholder="Search downloads..."
              title="Ctrl+F. Filters: status:failed  host:example.com  type:mp4"
              aria-label="Search downloads"
              className="field w-28 min-w-0 pl-7 pr-6 sm:w-48"
            />
            {d.search && (
              <button
                type="button"
                className="icon-btn absolute right-0.5 top-0.5"
                title="Clear search"
                onClick={() => d.onSearch('')}
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
          {(
            [
              { id: 'table', label: 'Table view', icon: Rows3 },
              { id: 'cards', label: 'Cards view', icon: LayoutList },
            ] as const
          ).map((v) => (
            <button
              key={v.id}
              type="button"
              title={v.label}
              aria-pressed={d.view === v.id}
              onClick={() => d.onView(v.id)}
              className={`icon-btn h-7 w-7 ${d.view === v.id ? 'bg-hover text-fg' : ''}`}
            >
              <v.icon className="h-4 w-4" />
            </button>
          ))}
          <button
            type="button"
            title="Details panel"
            aria-pressed={d.inspectorOpen}
            onClick={d.onToggleInspector}
            className={`icon-btn h-7 w-7 ${d.inspectorOpen ? 'bg-hover text-fg' : ''}`}
          >
            <PanelBottom className="h-4 w-4" />
          </button>
        </>
      )}
      <button type="button" className="icon-btn h-7 w-7" title="Toggle theme" onClick={onToggleTheme}>
        {dark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
      </button>
    </div>
  </div>
);
