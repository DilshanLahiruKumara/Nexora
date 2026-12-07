export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || bytes < 0) return 'Unknown';
  if (bytes === 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  const exp = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const val = bytes / Math.pow(1024, exp);
  return `${val >= 100 || exp === 0 ? val.toFixed(0) : val.toFixed(2)} ${units[exp]}`;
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

const IFACE_PALETTE = [
  { name: 'Cyan', bg: 'bg-cyan-500', text: 'text-cyan-400', stroke: '#06b6d4', hex: '#06b6d4' },
  { name: 'Emerald', bg: 'bg-emerald-500', text: 'text-emerald-400', stroke: '#10b981', hex: '#10b981' },
  { name: 'Violet', bg: 'bg-violet-500', text: 'text-violet-400', stroke: '#8b5cf6', hex: '#8b5cf6' },
  { name: 'Rose', bg: 'bg-rose-500', text: 'text-rose-400', stroke: '#f43f5e', hex: '#f43f5e' },
];

export function colorForInterface(ifaceId: string, allIds: string[]) {
  const idx = Math.max(0, allIds.indexOf(ifaceId));
  return IFACE_PALETTE[idx % IFACE_PALETTE.length];
}
