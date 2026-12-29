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
      <div className="text-xs text-fg3 py-2">
        File segments appear once the download starts in parts.
      </div>
    );
  }

  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
        <span className="text-xs font-semibold text-fg2">File Segments ({cells.length})</span>
        <div className="flex flex-wrap items-center gap-3 text-[11px] text-fg2">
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
            <span className="w-2.5 h-2.5 rounded-sm bg-dot-wait" />
            Reassigned parts
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2.5 rounded-sm bg-line" />
            Pending
          </span>
        </div>
      </div>

      <div className="grid gap-1" style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(12px, 1fr))' }}>
        {cells.map((cell) => {
          const ifaceName = cell.iface_id ? nameById.get(cell.iface_id) || cell.iface_id : 'Unassigned';
          const isWorkerActive = activeRegions.has(cell.index);
          const title = `Segment ${cell.index + 1}: ${formatBytes(cell.start_offset)} – ${formatBytes(cell.end_offset)}\nState: ${cell.state}\nAdapter: ${ifaceName}`;

          let bgStyle: React.CSSProperties | undefined;
          let cls = 'h-3 rounded-[2px] ';

          if (cell.state === 'pending' && !isWorkerActive) {
            cls += 'bg-line';
          } else if (cell.state === 'stolen') {
            cls += 'bg-dot-wait';
          } else if (cell.state === 'active' || isWorkerActive) {
            const c = colorForInterface(cell.iface_id || '', ifaceIds);
            cls += 'ring-1 ring-fg';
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
