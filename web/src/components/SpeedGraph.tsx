import React, { useEffect, useRef, useState } from 'react';
import { ChevronDown, ChevronUp } from 'lucide-react';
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
  activeCount?: number;
  routeLabel?: string;
  isTunneled?: boolean;
  defaultExpanded?: boolean;
}

export const SpeedGraph: React.FC<Props> = ({
  points,
  ifaceNames,
  polite,
  activeCount = 0,
  routeLabel,
  isTunneled = false,
  defaultExpanded = false,
}) => {
  const [expanded, setExpanded] = useState(defaultExpanded);

  const width = 760;
  const height = 156;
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

  const buildPath = (values: number[], ceiling: number, svgW = width, svgH = height, px = padX, py = padY) => {
    if (values.length < 2) return '';
    return values
      .map((val, idx) => {
        const x = px + (idx / Math.max(1, values.length - 1)) * (svgW - px * 2);
        const norm = Math.min(1, Math.max(0, val / ceiling));
        const y = svgH - py - norm * (svgH - py * 2);
        return `${idx === 0 ? 'M' : 'L'} ${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(' ');
  };

  const totalPath = buildPath(
    points.map((p) => p.totalBps),
    maxSpeed
  );
  const sparkW = 216;
  const sparkH = 38;
  const sparkPath = buildPath(
    points.map((p) => p.totalBps),
    maxSpeed,
    sparkW,
    sparkH,
    3,
    4
  );
  const rttPath = polite?.enabled
    ? buildPath(
        points.map((p) => p.rttMs),
        maxRTT
      )
    : '';

  const latest = points[points.length - 1];
  const latestSpeed = latest?.totalBps ?? 0;

  return (
    <div className="rounded-xl border border-slate-200 dark:border-slate-800/80 bg-white/90 dark:bg-[#0B1221]/90 backdrop-blur px-4 py-2.5 shadow-sm">
      <div className="flex flex-wrap items-center justify-between gap-3">
        {/* Left: Headline speed + active/route pills */}
        <div className="flex flex-wrap items-center gap-3 min-w-0">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="text-[10px] font-semibold uppercase tracking-wider text-slate-500 dark:text-slate-400">
                Live Telemetry
              </span>
              <span
                className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md text-[10px] font-semibold border ${
                  activeCount > 0
                    ? 'bg-cyan-500/15 text-cyan-600 dark:text-cyan-300 border-cyan-500/30'
                    : 'bg-slate-200/70 dark:bg-slate-800/80 text-slate-500 dark:text-slate-400 border-slate-300/60 dark:border-slate-700/60'
                }`}
              >
                <span
                  className={`w-1.5 h-1.5 rounded-full ${
                    activeCount > 0 ? 'bg-cyan-400 animate-pulse' : 'bg-slate-400'
                  }`}
                />
                {activeCount > 0 ? `${activeCount} active` : 'Idle'}
              </span>
            </div>

            <div className="flex items-baseline gap-2 mt-0.5">
              <span className="text-xl font-bold tracking-tight text-slate-900 dark:text-white font-mono tabular-nums">
                {formatSpeed(latestSpeed)}
              </span>
              <span className="px-2 py-0.5 rounded-full text-[11px] font-mono font-semibold tabular-nums bg-sky-500/10 text-sky-600 dark:text-sky-300 border border-sky-500/25">
                {formatMbps(latestSpeed)}
              </span>
              {expanded && (
                <span className="text-[11px] text-slate-500 dark:text-slate-400 font-mono">
                  Scale: {formatSpeed(maxSpeed)}
                </span>
              )}
            </div>
          </div>

          <div className="hidden md:flex flex-wrap items-center gap-2 pl-3 border-l border-slate-200 dark:border-slate-800/80 text-[11px]">
            {routeLabel && (
              <span
                className={`inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full border font-medium ${
                  isTunneled
                    ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-600 dark:text-emerald-300'
                    : 'bg-cyan-500/10 border-cyan-500/25 text-cyan-600 dark:text-cyan-300'
                }`}
              >
                <span
                  className={`w-1.5 h-1.5 rounded-full ${
                    isTunneled ? 'bg-emerald-400' : 'bg-cyan-400'
                  }`}
                />
                {routeLabel}
              </span>
            )}
            <span className="inline-flex items-center gap-1 text-slate-600 dark:text-slate-300">
              <span className="w-2 h-2 rounded-full bg-sky-400" />
              Combined
            </span>
            {ifaceNames.map((name) => {
              const c = colorForInterface(name, ifaceNames);
              return (
                <span key={name} className="inline-flex items-center gap-1 text-slate-600 dark:text-slate-300">
                  <span className="w-2 h-2 rounded-full" style={{ backgroundColor: c.hex }} />
                  {name}
                </span>
              );
            })}
            {polite?.enabled && (
              <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-amber-500/15 text-amber-600 dark:text-amber-300 border border-amber-500/30 font-mono">
                <span className="w-1.5 h-1.5 rounded-full bg-amber-400 animate-pulse" />
                RTT {polite.current_rtt_ms.toFixed(0)}ms
              </span>
            )}
          </div>
        </div>

        {/* Right: Compact inline sparkline + expand toggle */}
        <div className="flex items-center gap-2.5 shrink-0 ml-auto">
          {!expanded && (
            <div className="hidden sm:block w-44 md:w-52 h-10 rounded-lg border border-slate-200/80 dark:border-slate-800/80 bg-slate-50/70 dark:bg-[#070B14]/70 px-1.5 py-0.5">
              <svg viewBox={`0 0 ${sparkW} ${sparkH}`} className="w-full h-full overflow-visible">
                <defs>
                  <linearGradient id="nexoraSparkGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stopColor="#38bdf8" stopOpacity="0.32" />
                    <stop offset="100%" stopColor="#38bdf8" stopOpacity="0.02" />
                  </linearGradient>
                </defs>
                <line
                  x1={3}
                  y1={sparkH / 2}
                  x2={sparkW - 3}
                  y2={sparkH / 2}
                  stroke="currentColor"
                  className="text-slate-200 dark:text-slate-800"
                  strokeDasharray="3 3"
                />
                {sparkPath ? (
                  <>
                    <path
                      d={`${sparkPath} L ${sparkW - 3} ${sparkH - 4} L 3 ${sparkH - 4} Z`}
                      fill="url(#nexoraSparkGrad)"
                    />
                    <path
                      d={sparkPath}
                      fill="none"
                      stroke="#38bdf8"
                      strokeWidth="1.75"
                      strokeLinecap="round"
                    />
                  </>
                ) : (
                  <line
                    x1={3}
                    y1={sparkH - 4}
                    x2={sparkW - 3}
                    y2={sparkH - 4}
                    stroke="#334155"
                    strokeWidth="1"
                  />
                )}
              </svg>
            </div>
          )}

          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700/80 bg-slate-100/80 dark:bg-slate-800/70 hover:bg-slate-200/80 dark:hover:bg-slate-800 text-[11px] font-medium text-slate-600 dark:text-slate-300 transition"
          >
            {expanded ? (
              <>
                Compact <ChevronUp className="w-3.5 h-3.5" />
              </>
            ) : (
              <>
                Expand Chart <ChevronDown className="w-3.5 h-3.5" />
              </>
            )}
          </button>
        </div>
      </div>

      {expanded && (
        <div className="relative w-full h-40 mt-3 pt-2 border-t border-slate-200/80 dark:border-slate-800/80">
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
      )}
    </div>
  );
};
