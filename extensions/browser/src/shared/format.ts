// Size and speed display: 1024 divisor with B/KB/MB/GB/TB labels
// (Windows Explorer convention), matching the desktop app and CLI.
const UNITS = ['B', 'KB', 'MB', 'GB', 'TB'];

const roundUnit = (value: number, index: number): number =>
  Number(value.toFixed(index === 0 || value >= 100 ? 0 : value >= 10 ? 1 : 2));

export function formatBytes(bytes?: number): string {
  let value = bytes && Number.isFinite(bytes) && bytes > 0 ? bytes : 0;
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
  return `${rounded} ${UNITS[index]}`;
}

export function formatSpeed(bytesPerSecond?: number): string {
  return `${formatBytes(bytesPerSecond)}/s`;
}
