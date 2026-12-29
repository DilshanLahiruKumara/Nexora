# Privacy Policy — Nexora Browser Extension

**Effective Date:** December 12, 2026

**Extension Name:** Nexora — Download Manager & Media Detector

Nexora is an open-source, local-first desktop download manager. Your privacy is fundamental to Nexora's architecture.

## 1. Zero Cloud Servers & Zero Telemetry
Nexora uses no tracking or analytics and does not sell or share your information for advertising. The extension communicates with the desktop app through local Native Messaging (`com.nexora.downloadmanager`). Downloads still connect to the websites that serve the files.

## 2. What Data the Extension Accesses & Why
- **Download URLs, filenames, MIME types, and file sizes (`downloads` permission):** Used strictly when a download starts or when you right-click a link ("Download with Nexora") so the local Nexora engine can accelerate the transfer across your network interfaces.
- **Cookies and authentication** — When you send a link or the extension hands off an eligible download, it uses `cookies.getAll` on demand for that URL. It can also include the referring page and browser user agent. The desktop engine restricts cookies and authorization headers to the original host, scheme and port, including on redirects. Windows DPAPI protects saved session headers and pending confirmations under your Windows account.
- **Passive Media Stream Detection (`webRequest`, `tabs` permissions):** Inspects HTTP response headers locally in browser memory to list downloadable HTML5 audio/video streams for the active tab in the extension popup. Detected entries are kept in memory / local session storage only and cleared automatically when tabs close.
- **Extension Settings (`storage` permission):** Stores your local interception preferences (enabled toggle, minimum file size threshold, and ignored/allowed hosts) inside browser extension storage.

## 3. Data Retention & Deletion
- The desktop app clears saved job headers on completion. Unfinished jobs can retain encrypted headers for retries. Pending confirmations remain until you confirm or dismiss them. Removing a job clears its queue record.
- The desktop app prunes handoff records older than 24 hours at startup and periodically while running. This does not erase your download history or your browser’s own cookies.
- Closing a browser tab clears in-memory detected media items for that tab.
- Uninstalling the extension removes all extension storage immediately. Deleting your local Nexora data directory (`%LOCALAPPDATA%\Nexora`) removes all local queue history and DPAPI-encrypted download metadata.

## 4. Contact & Source Transparency
Nexora is 100% open-source. You can inspect every line of the extension, native messaging host, and local daemon source code directly in the project repository.
