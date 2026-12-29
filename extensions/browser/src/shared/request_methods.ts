// Only reject downloads explicitly observed as non-safe HTTP methods (POST/PUT/DELETE/PATCH).
// Unknown/expired/cold-start observations must allow capture so flaky 4G responses
// or MV3 service-worker restarts never leak GET downloads to the browser.
interface Observation {
  requestId: string;
  method: string;
  expiresAt: number;
}

const SAFE_METHODS = new Set(['GET', 'HEAD']);

export class RecentRequestMethods {
  private readonly entries = new Map<string, Observation[]>();
  private nextPruneAt = 0;

  constructor(private readonly ttlMs = 120_000) {}

  record(url: string, method: string, requestId: string, now = Date.now()): void {
    if (!url) return;
    if (now >= this.nextPruneAt) {
      this.prune(now);
      this.nextPruneAt = now + 5_000;
    }
    if (!this.entries.has(url) && this.entries.size >= 2048) {
      this.entries.clear();
    }
    const upper = (method || 'GET').toUpperCase();
    const observations = this.entries.get(url) || [];
    const prior = observations.find((entry) => entry.requestId === requestId);
    if (prior) {
      if (!SAFE_METHODS.has(upper)) {
        prior.method = upper;
      }
      prior.expiresAt = now + this.ttlMs;
    } else {
      if (observations.length >= 16) {
        observations.shift();
      }
      observations.push({ requestId, method: upper, expiresAt: now + this.ttlMs });
    }
    this.entries.set(url, observations);
  }

  recordRedirect(fromUrl: string, toUrl: string, requestId: string, now = Date.now()): void {
    if (!toUrl) return;
    const src = this.entries.get(fromUrl);
    const match = src?.find((entry) => entry.requestId === requestId);
    const inheritedMethod = match?.method || 'GET';
    this.record(toUrl, inheritedMethod, requestId, now);
  }

  /**
   * Returns false ONLY when url or finalUrl has an explicit live non-GET/HEAD
   * observation (e.g. POST form submission or POST->302->GET).
   * Missing/expired/ambiguous GET observations return true.
   */
  isAllowedDownloadMethod(url: string, finalUrl = '', now = Date.now()): boolean {
    this.prune(now);
    const hasNonSafe = (target: string): boolean => {
      if (!target) return false;
      const obs = this.entries.get(target);
      if (!obs || obs.length === 0) return false;
      return obs.some((entry) => !SAFE_METHODS.has(entry.method));
    };
    return !hasNonSafe(url) && !hasNonSafe(finalUrl);
  }

  private prune(now: number): void {
    for (const [url, entries] of this.entries) {
      const live = entries.filter((entry) => entry.expiresAt > now);
      if (live.length > 0) this.entries.set(url, live);
      else this.entries.delete(url);
    }
  }
}
