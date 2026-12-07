import React from 'react';
import { formatBytes, colorForInterface } from '../format';
import { InterfaceProgress, WorkerProgress, XRayCell } from '../types';

interface Props {
  cells: XRayCell[];
  interfaces: InterfaceProgress[];
  workers?: WorkerProgress[];
}

export const XRayBlockMap: React.FC<Props> = ({ cells, interfaces, workers = [] }) => {
  const ifaceIds = interfaces.map((i) => i.id);
  const nameById = new Map(interfaces.map((i) => [i.id, i.name]));
  const activeRegions = new Set(workers.map((w) => w.active_region_index));

  if (!cells || cells.length === 0) {
    return (
      <div className="text-xs text-slate-500 dark:text-slate-400 py-2">
        X-Ray block map will appear once segmented blocks begin transferring.
      </div>
    );
  }

  return (
    <div className="mt-3 pt-3 border-t border-slate-200 dark:border-slate-800/80">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
        <span className="text-xs font-semibold uppercase tracking-wider text-slate-500 dark:text-slate-400">
          Live Per-Interface X-Ray Block Map ({cells.length} regions)
        </span>
        <div className="flex flex-wrap items-center gap-3 text-[11px] text-slate-600 dark:text-slate-300">
          {interfaces.map((ifc) => {
            const c = colorForInterface(ifc.id, ifaceIds);
            return (
              <span key={ifc.id} className="inline-flex items-center gap-1">
                <span className="w-2.5 h-2.5 rounded-sm" style={{ backgroundColor: c.hex }} />
                {ifc.name} ({formatBytes(ifc.downloaded_bytes)})
              </span>
            );
          })}
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2.5 rounded-sm bg-amber-400" />
            Tail-Stolen / Raced
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2.5 rounded-sm bg-slate-300 dark:bg-slate-700" />
            Pending
          </span>
        </div>
      </div>

      <div className="grid grid-cols-12 sm:grid-cols-20 md:grid-cols-24 lg:grid-cols-30 gap-1" style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(12px, 1fr))' }}>
        {cells.map((cell) => {
          const ifaceName = cell.iface_id ? nameById.get(cell.iface_id) || cell.iface_id : 'Unassigned';
          const isWorkerActive = activeRegions.has(cell.index);
          const title = `Region #${cell.index + 1}: ${formatBytes(cell.start_offset)} – ${formatBytes(cell.end_offset)}\nState: ${cell.state}\nInterface: ${ifaceName}`;

          let bgStyle: React.CSSProperties | undefined;
          let cls = 'h-3 rounded-[3px] transition-all duration-200 ';

          if (cell.state === 'pending' && !isWorkerActive) {
            cls += 'bg-slate-200 dark:bg-slate-800';
          } else if (cell.state === 'stolen') {
            cls += 'bg-amber-400 ring-1 ring-amber-300/60';
          } else if (cell.state === 'active' || isWorkerActive) {
            const c = colorForInterface(cell.iface_id || '', ifaceIds);
            cls += 'animate-pulse ring-2 ring-white/80';
            bgStyle = { backgroundColor: c.hex, opacity: 0.9 };
          } else {
            const c = colorForInterface(cell.iface_id || '', ifaceIds);
            bgStyle = { backgroundColor: c.hex };
          }

          return <div key={cell.index} title={title} className={cls} style={bgStyle} />;
        })}
      </div>
    </div>
  );
};
