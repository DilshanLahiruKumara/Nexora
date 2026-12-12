// A URL can have multiple simultaneous requests. Never guess which one produced
// a download when the browser's download event does not expose its request ID.
interface Observation {
  requestId: string;
  method: string;
  expiresAt: number;
}

export class RecentRequestMethods {
  private readonly entries = new Map<string, Observation[]>();
  private nextPruneAt = 0;
  constructor(private readonly ttlMs = 30_000) {}

  record(url: string, method: string, requestId: string, now = Date.now()): void {
    if (now >= this.nextPruneAt) { this.prune(now); this.nextPruneAt = now + 5000; }
    // On overflow forget observations rather than making an unsafe association.
    if (!this.entries.has(url) && this.entries.size >= 2048) this.entries.clear();
    const observations = this.entries.get(url) || [];
    const prior = observations.find((entry) => entry.requestId === requestId);
    if (prior) {
      // A redirect chain can change method; remember any non-GET observation.
      if (method.toUpperCase() !== 'GET') prior.method = method.toUpperCase();
      prior.expiresAt = now + this.ttlMs;
    } else {
      if (observations.length >= 8) {
        observations.splice(0, observations.length, { requestId: '', method: 'AMBIGUOUS', expiresAt: now + this.ttlMs });
      } else {
        observations.push({ requestId, method: method.toUpperCase(), expiresAt: now + this.ttlMs });
      }
    }
    this.entries.set(url, observations);
  }

  isUnambiguousGet(url: string, finalUrl: string, now = Date.now()): boolean {
    this.prune(now);
    const original = this.entries.get(url);
    const final = this.entries.get(finalUrl || url);
    return !!original && !!final && original.length === 1 && final.length === 1 &&
      original[0].method === 'GET' && final[0].method === 'GET' &&
      original[0].requestId === final[0].requestId;
  }

  private prune(now: number): void {
    for (const [url, entries] of this.entries) {
      const live = entries.filter((entry) => entry.expiresAt > now);
      if (live.length) this.entries.set(url, live);
      else this.entries.delete(url);
    }
  }
}
