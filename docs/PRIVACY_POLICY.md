# Privacy Policy — Nexora Browser Extension

**Effective Date:** December 12, 2026

**Extension Name:** Nexora — Download Manager & Media Detector

Nexora v1.5.1 is local-first. The extension sends download information to the Nexora desktop app on this computer through the Native Messaging host `com.nexora.downloadmanager`. Nexora uses no tracking, analytics or advertising telemetry. It does not sell personal data. The desktop app connects to file and media providers to fetch downloads. Magnet transfers can contact trackers and peers.

## Automatic capture and cookies

Auto-Intercept Downloads is on by default. For each eligible handoff, the extension can automatically send the download URL, filename, size, media type, referring page, browser user agent and cookies matching the target URL to the local app. This can happen before you confirm a download in the desktop app. Cookies can authorize access to a signed-in account.

The extension calls `cookies.getAll` for the target URL when preparing a handoff. Manual link, media and in-page batch requests can also include these headers. Media requests may include a page title. Passive detection keeps candidates in tab memory. Turn off Auto-Intercept Downloads in the extension popup to stop new automatic captures. The extension can still check prior handoffs by request ID.

## Firefox consent

Firefox 140 or newer uses its built-in data consent prompt. Nexora declares `authenticationInfo`, `browsingActivity` and `websiteContent` as required under `data_collection_permissions` for session credentials, URLs, links and request information transmitted to the local app.

## Permissions

- `downloads` — Detect new downloads, pause eligible transfers and resume browser fallback. After desktop acceptance, cancel the browser transfer and remove its history entry.
- `nativeMessaging` — Send download requests and check queue and handoff status through the local Windows host.
- `alarms` — Recheck interrupted handoffs after the extension worker stops or restarts.
- `storage` — Keep local preferences, connection state, request IDs and recovery records so an interrupted handoff can be resolved.
- `webRequest` — Observe methods and redirects to avoid capturing known form submissions. Inspect response headers to identify media formats and sizes.
- `tabs` — Associate detected media with a tab, read its source address and title, and update its badge and progress display.
- `cookies` — Read cookies matching a download URL on demand so the desktop app can request files that require a signed-in session. This includes automatic capture.
- `contextMenus` — Offer commands for individual links, selected links and magnet links.
- `<all_urls>` — Support download and media detection, matching cookies and in-page controls across sites and frames, including separate file and media hosts.

## Retention and removal

The extension keeps handoff IDs and states locally without saving cookie values or download URLs in its recovery records. It clears resolved automatic records. Unconfirmed transfers can stay paused for manual review. Closing a tab clears its detected media list.

Windows DPAPI protects saved session headers and pending confirmations under your Windows account. Unfinished jobs can retain headers for retries. Nexora clears saved job headers on completion. Pending confirmations remain until confirmed or dismissed. The desktop app prunes handoff decisions older than 24 hours at startup and periodically. Download history, including URLs, remains separate.

Remove a job to clear its queue record. Uninstalling the extension removes its local storage. To remove desktop history and settings, close Nexora and delete `%LOCALAPPDATA%\Nexora`. Your browser manages its own cookies.

## Contact and source

[Dilshan Lahiru Kumara](https://dilshanlahiru.com) · [dlk.lahiru@gmail.com](mailto:dlk.lahiru@gmail.com) · [Nexora on GitHub](https://github.com/DilshanLahiruKumara/Nexora)
