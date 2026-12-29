export type UnitStyle = 'standard' | 'iec';

const UNIT_STYLE_KEY = 'nexora_unit_style';

export function getUnitStyle(): UnitStyle {
  try {
    return window.localStorage.getItem(UNIT_STYLE_KEY) === 'iec' ? 'iec' : 'standard';
  } catch {
    return 'standard';
  }
}

export function setUnitStyle(style: UnitStyle): void {
  try {
    window.localStorage.setItem(UNIT_STYLE_KEY, style);
  } catch {
    // storage unavailable: keep the default
  }
}

/** Display label for a binary (1024-based) unit: "MB" or "MiB" per preference. */
export function unitLabel(unit: 'B' | 'KB' | 'MB' | 'GB' | 'TB'): string {
  return unit === 'B' || getUnitStyle() === 'standard' ? unit : `${unit[0]}iB`;
}

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB'] as const;

const roundUnit = (value: number, index: number): number =>
  Number(value.toFixed(index === 0 || value >= 100 ? 0 : value >= 10 ? 1 : 2));

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || !Number.isFinite(bytes) || bytes < 0) return 'Unknown';
  let value = bytes;
  let index = 0;
  while (value >= 1024 && index < UNITS.length - 1) {
    value /= 1024;
    index++;
  }
  let rounded = roundUnit(value, index);
  if (rounded >= 1024 && index < UNITS.length - 1) {
    index++;
    rounded = roundUnit(rounded / 1024, index);
  }
  return `${rounded} ${unitLabel(UNITS[index])}`;
}

export function formatSpeed(bps: number | undefined | null): string {
  if (!bps || bps <= 0) return '0 B/s';
  return `${formatBytes(bps)}/s`;
}

export function formatMbps(bps: number | undefined | null): string {
  if (!bps || bps <= 0 || !Number.isFinite(bps)) return '0.0 Mbps';
  const mbps = (bps * 8) / 1_000_000;
  if (mbps >= 1000) {
    return `${(mbps / 1000).toFixed(2)} Gbps`;
  }
  return `${mbps.toFixed(1)} Mbps`;
}

export function formatETA(seconds: number | undefined | null): string {
  if (!seconds || seconds <= 0 || !Number.isFinite(seconds)) return '--';
  const s = Math.round(seconds);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  const rem = s % 60;
  if (m < 60) return `${m}m ${rem}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${m % 60}m`;
}

// Per-adapter data colours, used only by the chart and segment map.
const IFACE_PALETTE = ['#3B82F6', '#14B8A6', '#8B5CF6', '#D97706'].map((hex) => ({ hex }));

export function colorForInterface(ifaceId: string, allIds: string[]) {
  const idx = Math.max(0, allIds.indexOf(ifaceId));
  return IFACE_PALETTE[idx % IFACE_PALETTE.length];
}
