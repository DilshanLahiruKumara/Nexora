import React from 'react';

interface Props {
  title: string;
  body: string;
  items: string[];
  confirmLabel: string;
  onConfirm: () => void;
  onCancel: () => void;
}

export const ConfirmDialog: React.FC<Props> = ({ title, body, items, confirmLabel, onConfirm, onCancel }) => (
  <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
    <div role="alertdialog" aria-label={title} className="w-full max-w-sm rounded-xl border border-line bg-raised p-4 text-xs shadow-dialog">
      <h2 className="text-sm font-semibold">{title}</h2>
      <p className="mt-1 text-fg2">{body}</p>
      <ul className="mt-2 max-h-28 overflow-y-auto font-mono text-fg2">
        {items.map((item, i) => (
          <li key={i} className="truncate" title={item}>
            {item}
          </li>
        ))}
      </ul>
      <div className="mt-4 flex justify-end gap-2">
        <button type="button" autoFocus className="btn btn-outline" onClick={onCancel}>
          Cancel
        </button>
        <button type="button" className="btn bg-[#B91C1C] text-white hover:bg-[#991B1B] hover:text-white" onClick={onConfirm}>
          {confirmLabel}
        </button>
      </div>
    </div>
  </div>
);
