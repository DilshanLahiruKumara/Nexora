import { useEffect, useRef } from 'react';

export interface KeyboardNavHandlers {
  /** A dialog is open: only Escape is handled. */
  dialogOpen: boolean;
  /** The download list is showing, so row shortcuts apply. */
  listActive: boolean;
  escape: () => void;
  addUrl: () => void;
  focusSearch: () => void;
  selectAll: () => void;
  move: (delta: 1 | -1, extend: boolean) => void;
  open: () => void;
  toggleDetails: () => void;
  togglePause: () => void;
  showInFolder: () => void;
  remove: () => void;
  deleteFromDisk: () => void;
}

const NON_TEXT_INPUTS = ['checkbox', 'radio', 'button', 'submit', 'reset', 'range', 'file', 'color'];

export function isTypingTarget(el: Element | null): boolean {
  if (!el) return false;
  if (el.tagName === 'TEXTAREA' || el.tagName === 'SELECT') return true;
  if ((el as HTMLElement).isContentEditable) return true;
  return el.tagName === 'INPUT' && !NON_TEXT_INPUTS.includes((el as HTMLInputElement).type);
}

/** Desktop-style keyboard control of the download list. */
export function useKeyboardNav(handlers: KeyboardNavHandlers): void {
  const ref = useRef(handlers);
  ref.current = handlers;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229 || e.defaultPrevented) return;
      const h = ref.current;
      const target = document.activeElement;
      const typing = isTypingTarget(target);
      const ctrl = e.ctrlKey || e.metaKey;
      const key = e.key.toLowerCase();
      if (typing) return;
      if (e.key === 'Escape') {
        h.escape();
        return;
      }
      if (h.dialogOpen || e.altKey && ctrl) return;
      if (e.repeat && !['ArrowDown', 'ArrowUp'].includes(e.key)) return;

      const run = (action: () => void) => {
        e.preventDefault();
        action();
      };

      if (ctrl && !e.shiftKey && key === 'n') return run(h.addUrl);
      if (ctrl && !e.shiftKey && key === 'f') return run(h.focusSearch);
      if (!h.listActive) return;

      // A focused button or checkbox keeps its own Enter / Space behaviour.
      const onControl = Boolean(target && ['BUTTON', 'INPUT', 'A'].includes(target.tagName));

      if (ctrl && e.shiftKey && key === 'o') return run(h.showInFolder);
      if (ctrl && !e.shiftKey && key === 'a') return run(h.selectAll);
      if (ctrl) return;
      if (e.altKey) {
        if (e.key === 'Enter') run(h.toggleDetails);
        return;
      }
      if (e.key === 'ArrowDown') return run(() => h.move(1, e.shiftKey));
      if (e.key === 'ArrowUp') return run(() => h.move(-1, e.shiftKey));
      if (e.key === 'Delete') return run(e.shiftKey ? h.deleteFromDisk : h.remove);
      if (onControl) return;
      if (e.key === 'Enter') return run(h.open);
      if (e.code === 'Space' || e.key === ' ') return run(h.togglePause);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);
}
