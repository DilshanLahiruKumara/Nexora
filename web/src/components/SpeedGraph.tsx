import React from 'react';
import { colorForInterface, formatMbps, formatSpeed } from '../format';
import { PoliteTelemetry } from '../types';

export interface SpeedPoint {
  ts: number;
  totalBps: number;
  perIface: Record<string, number>;
  rttMs: number;
}

const ceilingOf = (points: SpeedPoint[]) =>
  Math.max(512 * 1024, ...points.map((p) => p.totalBps)) * 1.15;

function linePath(values: number[], ceiling: number, w: number, h: number): string {
  if (values.length < 2) return '';
  return values
    .map((v, i) => {
      const x = (i / (values.length - 1)) * w;
      const y = h - 1 - Math.min(1, Math.max(0, v / ceiling)) * (h - 2);
      return `${i === 0 ? 'M' : 'L'} ${x.toFixed(1)} ${y.toFixed(1)}`;
    })
    .join(' ');
}

export const Sparkline: React.FC<{ points: SpeedPoint[] }> = ({ points }) => (
  <svg viewBox="0 0 64 16" className="h-4 w-16 text-accent" aria-hidden="true">
    <path
      d={linePath(points.map((p) => p.totalBps), ceilingOf(points), 64, 16) || 'M 0 15 L 64 15'}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.25"
    />
  </svg>
);

interface ChartProps {
  points: SpeedPoint[];
  ifaceNames: string[];
  polite: PoliteTelemetry | null;
}

export const ThroughputChart: React.FC<ChartProps> = ({ points, ifaceNames, polite }) => {
  const w = 760;
  const h = 120;
  const ceiling = ceilingOf(points);
  const latest = points[points.length - 1]?.totalBps ?? 0;
  const maxRtt = Math.max(100, ...points.map((p) => p.rttMs));

  return (
    <section aria-label="Throughput" className="px-2 py-1 text-xs">
      <div className="mb-1 flex flex-wrap items-center gap-x-4 gap-y-1">
        <span className="font-semibold">Throughput &amp; latency</span>
        <span>
          {formatSpeed(latest)} <span className="text-fg3">{formatMbps(latest)}</span>
        </span>
        <span className="text-fg3">Scale {formatSpeed(ceiling)}</span>
        {ifaceNames.map((name) => (
          <span key={name} className="inline-flex items-center gap-1 text-fg2">
            <span
              className="h-1.5 w-1.5 rounded-full"
              style={{ backgroundColor: colorForInterface(name, ifaceNames).hex }}
            />
            {name}
          </span>
        ))}
        {polite?.enabled ? (
          <span className="text-warn">Latency {polite.current_rtt_ms.toFixed(0)} ms</span>
        ) : (
          <span className="text-fg2">Enable Adaptive Limit to measure latency</span>
        )}
      </div>
      <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className="h-24 w-full text-accent">
        {[0.25, 0.5, 0.75].map((f) => (
          <line key={f} x1={0} x2={w} y1={h * f} y2={h * f} className="stroke-line" />
        ))}
        <path
          d={linePath(points.map((p) => p.totalBps), ceiling, w, h)}
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          vectorEffect="non-scaling-stroke"
        />
        {ifaceNames.map((name) => (
          <path
            key={name}
            d={linePath(points.map((p) => p.perIface[name] ?? 0), ceiling, w, h)}
            fill="none"
            stroke={colorForInterface(name, ifaceNames).hex}
            strokeWidth="1"
            vectorEffect="non-scaling-stroke"
          />
        ))}
        {polite?.enabled && (
          <path
            d={linePath(points.map((p) => p.rttMs), maxRtt, w, h)}
            fill="none"
            className="stroke-warn"
            strokeDasharray="5 3"
            vectorEffect="non-scaling-stroke"
          />
        )}
      </svg>
    </section>
  );
};
