import { useEffect, useRef, useState } from 'react';
import { extractLinks } from '../links';

export interface DropResult {
  links: string[];
  torrent?: File;
  error?: string;
}

const MAX_LIST_BYTES = 1024 * 1024;

async function readDrop(data: DataTransfer): Promise<DropResult> {
  // Read the string payloads first: the DataTransfer empties after the event.
  const text = data.getData('text/uri-list') || data.getData('text/plain');
  const files = Array.from(data.files);
  const torrent = files.find((f) => /\.torrent$/i.test(f.name));
  if (torrent) return { links: [], torrent };
  const list = files.find((f) => /\.txt$/i.test(f.name));
  if (list) {
    if (list.size > MAX_LIST_BYTES) return { links: [], error: 'That list is larger than 1 MB.' };
    const links = extractLinks(await list.text());
    return links.length ? { links } : { links, error: `No links found in ${list.name}.` };
  }
  const links = extractLinks(text);
  return links.length ? { links } : { links, error: 'Drop a web link, magnet link, .torrent or .txt file.' };
}

/** Accepts links and files dropped anywhere on the window. */
export function useDropIntake(enabled: boolean, onDrop: (result: DropResult) => void): boolean {
  const [dragging, setDragging] = useState(false);
  const ref = useRef({ enabled, onDrop });
  ref.current = { enabled, onDrop };

  useEffect(() => {
    let depth = 0;
    let internal = false;
    const accepts = (e: DragEvent) => {
      const types = Array.from(e.dataTransfer?.types || []);
      if (internal) return false;
      if (types.includes('Files')) return true;
      return types.includes('text/uri-list') || types.includes('text/plain');
    };
    const reset = () => {
      depth = 0;
      setDragging(false);
    };
    const start = () => {
      internal = true;
    };
    const end = () => {
      internal = false;
      reset();
    };
    const enter = (e: DragEvent) => {
      if (!accepts(e)) return;
      e.preventDefault();
      depth++;
      if (ref.current.enabled) setDragging(true);
    };
    const over = (e: DragEvent) => {
      if (!accepts(e)) return;
      e.preventDefault(); // otherwise the webview navigates to the dropped item
      if (e.dataTransfer) e.dataTransfer.dropEffect = ref.current.enabled ? 'copy' : 'none';
    };
    const leave = () => {
      if (depth > 0 && --depth === 0) setDragging(false);
    };
    const drop = (e: DragEvent) => {
      if (!accepts(e) || !e.dataTransfer) return;
      e.preventDefault();
      reset();
      if (ref.current.enabled) {
        readDrop(e.dataTransfer)
          .catch(() => ({ links: [], error: 'Could not read the dropped file.' }))
          .then((result) => { if (ref.current.enabled) ref.current.onDrop(result); });
      }
    };
    const events = { dragstart: start, dragend: end, dragenter: enter, dragover: over, dragleave: leave, drop };
    for (const [name, fn] of Object.entries(events)) window.addEventListener(name, fn as EventListener);
    return () => {
      for (const [name, fn] of Object.entries(events)) window.removeEventListener(name, fn as EventListener);
    };
  }, []);

  return dragging;
}
