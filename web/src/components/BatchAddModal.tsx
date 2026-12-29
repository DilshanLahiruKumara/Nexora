import React, { useState } from 'react';
import { api } from '../api';
import { extractLinks, isMagnet } from '../links';

interface Props {
  links: string[];
  onClose: () => void;
  onAdded: () => void;
}

/** Adds a list of links with the default folder and category rules. */
export const BatchAddModal: React.FC<Props> = ({ links, onClose, onAdded }) => {
  const [text, setText] = useState(links.join('\n'));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const parsed = extractLinks(text);

  const add = async (startPaused: boolean) => {
    setBusy(true);
    setError('');
    const failed: string[] = [];
    let reason = '';
    for (const link of parsed) {
      try {
        if (isMagnet(link)) await api.addTorrent({ magnet_or_path: link, start_paused: startPaused });
        else await api.addJob({ url: link, start_paused: startPaused });
      } catch (err) {
        failed.push(link);
        reason = err instanceof Error ? err.message : 'Could not add the link';
      }
    }
    onAdded();
    setBusy(false);
    if (failed.length === 0) {
      onClose();
      return;
    }
    // Keep only what still needs attention.
    setText(failed.join('\n'));
    setError(`${failed.length} of ${parsed.length} links were not added: ${reason}`);
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div role="dialog" aria-label="Add links" className="w-full max-w-xl rounded-xl border border-line bg-raised p-4 text-xs shadow-dialog">
        <h2 className="text-sm font-semibold">Add {parsed.length} links</h2>
        <p className="mt-1 text-fg2">One link per line. Each uses your default folder and category rules.</p>
        <textarea
          disabled={busy}
          autoFocus
          value={text}
          onChange={(e) => setText(e.target.value)}
          rows={10}
          spellCheck={false}
          className="mt-2 w-full rounded border border-line bg-surface p-2 font-mono text-fg"
        />
        {error && <p className="mt-2 text-bad">{error}</p>}
        <div className="mt-3 flex justify-end gap-2">
          <button type="button" className="btn btn-outline" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="btn btn-outline" disabled={busy || !parsed.length} onClick={() => add(true)}>
            Download later
          </button>
          <button type="button" className="btn btn-primary" disabled={busy || !parsed.length} onClick={() => add(false)}>
            {busy ? 'Adding…' : 'Start downloads'}
          </button>
        </div>
      </div>
    </div>
  );
};
