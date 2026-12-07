# Privacy Policy — Nexora Browser Extension

**Effective Date:** December 7, 2026  
**Extension Name:** Nexora — Download Manager & Media Detector  

Nexora is an open-source, local-first desktop download manager. Your privacy is fundamental to Nexora's architecture.

## 1. Zero Cloud Servers & Zero Telemetry
- The Nexora browser extension **never transmits any data to remote servers, analytics services, or third parties**.
- All communication occurs exclusively on your local machine over Windows Native Messaging (`com.nexora.downloadmanager`) to the locally running Nexora Desktop Daemon (`127.0.0.1` / owner-restricted Windows Named Pipe).

## 2. What Data the Extension Accesses & Why
- **Download URLs, filenames, MIME types, and file sizes (`downloads` permission):** Used strictly when a download starts or when you right-click a link ("Download with Nexora") so the local Nexora engine can accelerate the transfer across your network interfaces.
- **Request Cookies, Referer, and Authorization Headers (`cookies`, `webRequest` permissions):** Used solely to attach required session headers when you initiate an authenticated download (for example, files behind an account login or time-limited signed links). These headers are:
  - Transferred only over local OS-secured IPC directly to the Nexora daemon.
  - **Encrypted on disk using Windows DPAPI** (`CryptProtectData` bound to your Windows user account).
  - **Never logged** and **never exposed** back to UI or telemetry views.
- **Passive Media Stream Detection (`webRequest`, `tabs` permissions):** Inspects HTTP response headers locally in browser memory to list downloadable HTML5 audio/video streams for the active tab in the extension popup. Detected entries are kept in memory / local session storage only and cleared automatically when tabs close.
- **Extension Settings (`storage` permission):** Stores your local interception preferences (enabled toggle, minimum file size threshold, and ignored/allowed hosts) inside browser extension storage.

## 3. Data Retention & Deletion
- Browsing history is never recorded or exported.
- Closing a browser tab clears in-memory detected media items for that tab.
- Uninstalling the extension removes all extension storage immediately. Deleting your local Nexora data directory (`%LOCALAPPDATA%\Nexora`) removes all local queue history and DPAPI-encrypted download metadata.

## 4. Contact & Source Transparency
Nexora is 100% open-source. You can inspect every line of the extension, native messaging host, and local daemon source code directly in the project repository.
