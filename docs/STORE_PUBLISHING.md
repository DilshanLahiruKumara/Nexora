# Browser Extension Store Publishing & Universal Native Messaging Guide

Nexora ships a single Manifest V3 extension codebase in `extensions/browser/` with target builds for **Chrome/Chromium**, **Microsoft Edge**, and **Mozilla Firefox**, backed by a universal **7-browser HKCU Native Messaging installer** (`chrome`, `edge`, `brave`, `vivaldi`, `opera`, `chromium`, `firefox`).

---

## 1. Build All Extension Bundles

From the repository root (or inside `extensions/browser/`):

```powershell
cd extensions\browser
npm ci
npm run typecheck
npm run build
```

This produces clean, store-ready bundles under `extensions/browser/dist/`:
- `dist/chrome/` (Chrome, Brave, Vivaldi, Opera, Chromium)
- `dist/edge/` (Microsoft Edge Add-ons)
- `dist/firefox/` (Mozilla AMO)

And `scripts/build-release.ps1` packages versioned zip archives (`nexora-extension-{chrome,edge,firefox}-v1.1.0.zip`) into `release/`.

---

## 2. Store Submission Checklist

### A. Mozilla Firefox Add-ons (AMO)
- **Manifest location:** `extensions/browser/manifests/firefox.json`
- **Gecko ID:** `nexora@dilshanlahiru.com`
- **Minimum Version:** Firefox `121.0+`
- **Data Collection Declaration:** `"data_collection_permissions": { "required": ["none"] }` is already configured under `browser_specific_settings.gecko`.
- **Upload:** Zip the contents of `extensions/browser/dist/firefox/` (`nexora-extension-firefox-vX.Y.Z.zip`) to AMO Developer Hub and attach source bundle if requested (`extensions/browser/`).

### B. Microsoft Edge Add-ons
- **Manifest location:** `extensions/browser/manifests/edge.json`
- **Upload:** Zip `extensions/browser/dist/edge/` (`nexora-extension-edge-vX.Y.Z.zip`) to Partner Center -> Microsoft Edge Add-ons.
- **Privacy Policy:** Link to `docs/PRIVACY_POLICY.md` (100% local Named Pipe IPC, zero telemetry, zero remote servers).

### C. Google Chrome Web Store
- **Manifest location:** `extensions/browser/manifests/chrome.json`
- **Supported Browsers via CRX / Web Store:** Google Chrome, Brave, Vivaldi, Opera, Chromium.
- **Permission Justifications:**
  - `downloads`: Intercept user-initiated file downloads to hand off to local multi-NIC acceleration.
  - `nativeMessaging`: Communicate strictly with local `com.nexora.downloadmanager` host over owner-ACL Windows Named Pipes (`\\.\pipe\nexora-ipc-<SID>`).
  - `webRequest` + host access: Detect direct HTML5 media streams (`mp4`, `m3u8`, `mpd`) and forward authenticated session cookies only on explicit download handoff.
  - `storage`: Persist user toggle preferences locally.

---

## 3. Pinning Published Store IDs (Post-Approval)

Once approved by Google Chrome Web Store and Microsoft Edge Add-ons, update **4 lines** so future installs & Inno Setup upgrades automatically trust the Store IDs out of the box:

1. **`internal/ipc/store_ids.go`** (lines 8–9):
   ```go
   ChromeStoreExtensionID = "<32-char-chrome-web-store-id>"
   EdgeStoreExtensionID   = "<32-char-edge-addons-store-id>"
   ```

2. **`installer/nexora.iss`** (lines 4–9):
   ```iss
   #ifndef ChromeStoreExtID
     #define ChromeStoreExtID "<32-char-chrome-web-store-id>"
   #endif
   #ifndef EdgeStoreExtID
     #define EdgeStoreExtID "<32-char-edge-addons-store-id>"
   #endif
   ```

When both values are non-empty:
- `nexora install-native-host --auto` merges them automatically into `com.nexora.downloadmanager.chromium.json` and `com.nexora.downloadmanager.edge.json` while **preserving** any unpacked extension IDs stored in `%LOCALAPPDATA%\Nexora\native-host\registered_origins.json`.
- `Nexora-Setup.exe` writes the optional zero-admin `HKCU\Software\Google\Chrome\Extensions\<ID>` and `HKCU\Software\Microsoft\Edge\Extensions\<ID>` keys cleanly.

---

## 4. Testing Unpacked & Side-Loaded Extensions Locally

1. Check all 7 browser HKCU keys:
   ```powershell
   nexora install-native-host --status
   ```
2. Register an unpacked extension ID from `chrome://extensions`, `edge://extensions`, `brave://extensions`, `vivaldi://extensions`, or `opera://extensions`:
   ```powershell
   nexora install-native-host --chrome-id "<32-char-id>"
   nexora install-native-host --edge-id "<32-char-id>"
   nexora install-native-host --brave-id "<32-char-id>" --vivaldi-id "<32-char-id>" --opera-id "<32-char-id>"
   ```
   You can also register unpacked IDs directly from **Desktop UI -> Recipes & Settings -> Browser Integration Status**.
