import React, { useEffect, useRef } from 'react';
import { formatSpeed, formatMbps, colorForInterface } from '../format';
import { PoliteTelemetry } from '../types';

export interface SpeedPoint {
  ts: number;
  totalBps: number;
  perIface: Record<string, number>;
  rttMs: number;
}

interface Props {
  points: SpeedPoint[];
  ifaceNames: string[];
  polite: PoliteTelemetry | null;
}

export const SpeedGraph: React.FC<Props> = ({ points, ifaceNames, polite }) => {
  const width = 760;
  const height = 160;
  const padX = 8;
  const padY = 14;

  const smoothedMaxRef = useRef<number>(1024 * 1024);

  // Outlier-resistant rolling visible peak: uses the 2nd-highest value when >= 6
  // samples exist so a 1-frame burst does not squash the steady throughput curve,
  // combined with the recent 15-sample window and gentle downward EWMA decay.
  const allSpeeds = points.flatMap((p) => [p.totalBps, ...Object.values(p.perIface)]);
  const recentSpeeds = points.slice(-15).flatMap((p) => [p.totalBps, ...Object.values(p.perIface)]);
  const sortedVisible = [...allSpeeds].sort((a, b) => b - a);
  const robustVisiblePeak = sortedVisible.length >= 6 ? sortedVisible[1] : (sortedVisible[0] ?? 0);
  const recentPeak = recentSpeeds.length > 0 ? Math.max(...recentSpeeds) : 0;
  const targetCeiling = Math.max(512 * 1024, Math.max(robustVisiblePeak, recentPeak) * 1.15);

  const prevCeiling = smoothedMaxRef.current;
  const maxSpeed =
    targetCeiling > prevCeiling
      ? targetCeiling * 0.55 + prevCeiling * 0.45
      : targetCeiling * 0.2 + prevCeiling * 0.8;

  useEffect(() => {
    smoothedMaxRef.current = maxSpeed;
  }, [maxSpeed]);

  const maxRTT = Math.max(100, ...points.map((p) => p.rttMs));

  const buildPath = (values: number[], ceiling: number) => {
    if (values.length < 2) return '';
    return values
      .map((val, idx) => {
        const x = padX + (idx / Math.max(1, values.length - 1)) * (width - padX * 2);
        const norm = Math.min(1, Math.max(0, val / ceiling));
        const y = height - padY - norm * (height - padY * 2);
        return `${idx === 0 ? 'M' : 'L'} ${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(' ');
  };

  const totalPath = buildPath(
    points.map((p) => p.totalBps),
    maxSpeed
  );
  const rttPath = polite?.enabled
    ? buildPath(
        points.map((p) => p.rttMs),
        maxRTT
      )
    : '';

  const latest = points[points.length - 1];

  return (
    <div className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 backdrop-blur p-4 shadow-sm">
      <div className="flex flex-wrap items-center justify-between gap-3 mb-2">
        <div>
          <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-500 dark:text-slate-400">
            Live Throughput &amp; Polite RTT Telemetry
          </h3>
          <div className="flex flex-wrap items-baseline gap-2.5 mt-0.5">
            <span className="text-2xl font-bold tracking-tight text-slate-900 dark:text-white font-mono">
              {formatSpeed(latest?.totalBps ?? 0)}
            </span>
            <span className="px-2 py-0.5 rounded-full text-xs font-mono font-semibold bg-sky-500/10 text-sky-600 dark:text-sky-300 border border-sky-500/25">
              {formatMbps(latest?.totalBps ?? 0)}
            </span>
            <span className="text-xs text-slate-500 dark:text-slate-400">
              Scale: {formatSpeed(maxSpeed)}
            </span>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <span className="inline-flex items-center gap-1.5 text-slate-700 dark:text-slate-200">
            <span className="w-2.5 h-2.5 rounded-full bg-sky-400" />
            Combined
          </span>
          {ifaceNames.map((name) => {
            const c = colorForInterface(name, ifaceNames);
            return (
              <span key={name} className="inline-flex items-center gap-1.5 text-slate-600 dark:text-slate-300">
                <span className="w-2.5 h-2.5 rounded-full" style={{ backgroundColor: c.hex }} />
                {name}
              </span>
            );
          })}
          {polite?.enabled && (
            <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-amber-500/15 text-amber-600 dark:text-amber-300 border border-amber-500/30">
              <span className="w-2 h-2 rounded-full bg-amber-400 animate-pulse" />
              RTT {polite.current_rtt_ms.toFixed(1)} ms ({polite.state})
            </span>
          )}
        </div>
      </div>

      <div className="relative w-full h-40">
        <svg viewBox={`0 0 ${width} ${height}`} className="w-full h-full overflow-visible">
          <defs>
            <linearGradient id="nexoraTotalGrad" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="#38bdf8" stopOpacity="0.28" />
              <stop offset="100%" stopColor="#38bdf8" stopOpacity="0.0" />
            </linearGradient>
          </defs>
          {[0.25, 0.5, 0.75].map((frac) => {
            const y = height - padY - frac * (height - padY * 2);
            return (
              <line
                key={frac}
                x1={padX}
                y1={y}
                x2={width - padX}
                y2={y}
                stroke="currentColor"
                className="text-slate-200 dark:text-slate-800"
                strokeDasharray="4 4"
              />
            );
          })}

          {totalPath && (
            <>
              <path
                d={`${totalPath} L ${width - padX} ${height - padY} L ${padX} ${height - padY} Z`}
                fill="url(#nexoraTotalGrad)"
              />
              <path d={totalPath} fill="none" stroke="#38bdf8" strokeWidth="2.5" strokeLinecap="round" />
            </>
          )}

          {ifaceNames.map((name) => {
            const c = colorForInterface(name, ifaceNames);
            const p = buildPath(
              points.map((pt) => pt.perIface[name] ?? 0),
              maxSpeed
            );
            if (!p) return null;
            return (
              <path
                key={name}
                d={p}
                fill="none"
                stroke={c.hex}
                strokeWidth="1.75"
                strokeOpacity="0.85"
                strokeLinecap="round"
              />
            );
          })}

          {rttPath && (
            <path
              d={rttPath}
              fill="none"
              stroke="#f59e0b"
              strokeWidth="1.5"
              strokeDasharray="5 3"
              strokeLinecap="round"
            />
          )}
        </svg>
      </div>
    </div>
  );
};
