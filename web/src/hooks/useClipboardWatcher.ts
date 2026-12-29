import { useCallback, useEffect, useRef, useState } from 'react';
import { extractLinks, isDirectDownload } from '../links';
import { getClipboardWatch } from '../prefs';

/**
 * When opted in, offers a newly copied download link each time the window gains
 * focus. The clipboard is never read while the setting is off.
 */
export function useClipboardWatcher(isKnown: (url: string) => boolean) {
  const [offer, setOffer] = useState<string | null>(null);
  const seen = useRef('');
  const known = useRef(isKnown);
  known.current = isKnown;

  useEffect(() => {
    let active = true;
    const onFocus = async () => {
      if (!getClipboardWatch()) {
        setOffer(null);
        return;
      }
      try {
        const text = (await navigator.clipboard.readText()).trim();
        if (!active || !getClipboardWatch() || !document.hasFocus()) return;
        if (text === seen.current) return;
        const links = extractLinks(text);
        const fresh = links.length === 1 && links[0] === text && isDirectDownload(text) && !known.current(text);
        seen.current = fresh ? text : '';
        setOffer(fresh ? text : null);
      } catch {
        if (active) setOffer(null);
      }
    };
    window.addEventListener('focus', onFocus);
    const reset = () => {
      if (!getClipboardWatch()) {
        seen.current = '';
        setOffer(null);
      }
    };
    window.addEventListener('clipboard-watch-change', reset);
    return () => {
      active = false;
      window.removeEventListener('focus', onFocus);
      window.removeEventListener('clipboard-watch-change', reset);
    };
  }, []);

  return {
    offer: offer && !isKnown(offer) ? offer : null,
    dismiss: useCallback(() => setOffer(null), []),
    /** Marks text Nexora itself copied, so it is not offered back. */
    ignore: useCallback((text: string) => {
      seen.current = text.trim();
    }, []),
  };
}
