/**
 * Safely collects Cookie, Referer, and User-Agent headers for an authenticated download.
 * Never logs Cookie or Authorization values to console or telemetry.
 */
export async function collectRequestHeaders(
  targetUrl: string,
  referrerUrl?: string
): Promise<Record<string, string>> {
  const headers: Record<string, string> = {};

  if (typeof navigator !== 'undefined' && navigator.userAgent) {
    headers['User-Agent'] = navigator.userAgent;
  }

  if (referrerUrl && /^https?:\/\//i.test(referrerUrl)) {
    headers['Referer'] = referrerUrl;
  }

  try {
    if (chrome.cookies?.getAll && /^https?:\/\//i.test(targetUrl)) {
      const cookies = await chrome.cookies.getAll({ url: targetUrl });
      if (cookies.length > 0) {
        headers['Cookie'] = cookies.map((c) => `${c.name}=${c.value}`).join('; ');
      }
    }
  } catch {
    // Ignore cookie read errors (e.g., restricted browser scheme); download proceeds without cookies.
  }

  return headers;
}
