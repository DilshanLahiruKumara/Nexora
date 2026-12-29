import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';

export interface MenuItem {
  label: string;
  shortcut?: string;
  disabled?: boolean;
  danger?: boolean;
  run: () => void;
}

export type MenuEntry = MenuItem | 'separator';

interface Props {
  x: number;
  y: number;
  entries: MenuEntry[];
  onClose: () => void;
}

const EDGE = 4;

export const ContextMenu: React.FC<Props> = ({ x, y, entries, onClose }) => {
  const ref = useRef<HTMLDivElement>(null);
  const [position, setPosition] = useState<{ left: number; top: number } | null>(null);

  // Open down-right of the pointer, flipping to the other side near an edge.
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const { width, height } = el.getBoundingClientRect();
    const left = x + width + EDGE > window.innerWidth ? x - width : x;
    const top = y + height + EDGE > window.innerHeight ? y - height : y;
    setPosition({
      left: Math.max(EDGE, Math.min(left, window.innerWidth - width - EDGE)),
      top: Math.max(EDGE, Math.min(top, window.innerHeight - height - EDGE)),
    });
  }, [x, y]);

  useEffect(() => {
    if (position) ref.current?.focus();
  }, [position]);

  useEffect(() => {
    const onPointer = (e: PointerEvent) => {
      if (!ref.current?.contains(e.target as Node)) onClose();
    };
    const onWheel = (e: WheelEvent) => {
      if (!ref.current?.contains(e.target as Node)) onClose();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return;
      // The menu owns the keyboard while it is open.
      e.stopPropagation();
      if (e.key === 'Escape' || e.key === 'Tab') {
        e.preventDefault();
        onClose();
        return;
      }
      if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp' && e.key !== 'Home' && e.key !== 'End') return;
      e.preventDefault();
      const items = Array.from(ref.current?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') || []);
      const at = items.indexOf(document.activeElement as HTMLButtonElement);
      const next =
        e.key === 'Home'
          ? 0
          : e.key === 'End'
          ? items.length - 1
          : e.key === 'ArrowDown'
          ? (at + 1) % items.length
          : (at <= 0 ? items.length : at) - 1;
      items[next]?.focus();
    };
    window.addEventListener('pointerdown', onPointer, true);
    window.addEventListener('keydown', onKey, true);
    window.addEventListener('resize', onClose);
    window.addEventListener('blur', onClose);
    window.addEventListener('wheel', onWheel, { passive: true });
    return () => {
      window.removeEventListener('pointerdown', onPointer, true);
      window.removeEventListener('keydown', onKey, true);
      window.removeEventListener('resize', onClose);
      window.removeEventListener('blur', onClose);
      window.removeEventListener('wheel', onWheel);
    };
  }, [onClose]);

  return (
    <div
      ref={ref}
      role="menu"
      tabIndex={-1}
      onContextMenu={(e) => e.preventDefault()}
      className="fixed z-40 w-64 max-w-[calc(100vw-8px)] max-h-[calc(100vh-8px)] overflow-y-auto overscroll-contain rounded-lg border border-line bg-raised p-1 text-xs shadow-dialog outline-none"
      style={position ?? { left: x, top: y, visibility: 'hidden' }}
    >
      {entries.map((entry, i) =>
        entry === 'separator' ? (
          <div key={i} role="separator" className="mx-1 my-1 border-t border-line" />
        ) : (
          <button
            key={entry.label}
            type="button"
            role="menuitem"
            disabled={entry.disabled}
            onClick={() => {
              onClose();
              entry.run();
            }}
            className={`flex h-7 w-full items-center justify-between gap-2 rounded px-2 text-left hover:bg-hover focus:bg-hover focus:outline-none disabled:pointer-events-none disabled:opacity-40 ${
              entry.danger ? 'text-bad' : 'text-fg'
            }`}
          >
            <span>{entry.label}</span>
            {entry.shortcut && <span className="text-[11px] text-fg3">{entry.shortcut}</span>}
          </button>
        )
      )}
    </div>
  );
};
