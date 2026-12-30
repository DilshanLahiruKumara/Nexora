# Nexora v1.5.1 browser store submissions

## 1. Build and verify

From the repository root on Windows, run the following commands.

```powershell
Set-Location extensions\browser
npm ci
npm run typecheck
node --test test/handoff.test.mjs
npm run build
Set-Location ..\..
.\scripts\build-release.ps1 -Version "1.5.1"
```

Use the versioned archives in `release/`. Verify their hashes against `SHA256SUMS.txt` and check that each extension has a root manifest and forward-slash paths. Test automatic capture with browser Save As enabled, fallback with the desktop host unavailable and restart recovery. Confirm the floating media panel stays hidden on restricted video hosts, including short links and privacy-enhanced embeds.

## 2. Update the published listings

| Store | Existing listing ID | Archive |
| --- | --- | --- |
| Chrome Web Store | `acndbinkfmakejpabikfkhhbmmbbicii` | `nexora-extension-chrome-v1.5.1.zip` |
| Microsoft Edge Add-ons | `odpeamgoacnacdcoejdfdecohgjpmafm` | `nexora-extension-edge-v1.5.1.zip` |
| Firefox AMO | `nexora@dilshanlahiru.com` | `nexora-extension-firefox-v1.5.1.zip` |

Chrome and Edge use their existing store listings. Keep the published IDs in `internal/ipc/store_ids.go` and `installer/nexora.iss`. Firefox embeds its ID in the Gecko manifest. Attach `nexora-extension-source-v1.5.1.zip` for AMO review with the reproduction steps `npm ci` and `npm run build` from the extracted source root. Compare `dist/firefox/` to the submitted archive.

Firefox 140 or newer uses its built-in data consent prompt. Nexora declares `authenticationInfo`, `browsingActivity` and `websiteContent` as required under `data_collection_permissions` for session credentials, URLs, links and request information transmitted to the local app. Local Native Messaging is a transmission under [Mozilla's add-on policies](https://extensionworkshop.com/documentation/publish/add-on-policies/). Review the [Firefox data categories](https://extensionworkshop.com/documentation/develop/firefox-builtin-data-consent/) and test the consent prompt on installation and upgrade.

## 3. Privacy disclosures and permission justifications

Use the [public privacy policy](https://dilshanlahiru.com/nexora/privacy.html) after verifying that the [repository copy](PRIVACY_POLICY.md) and the live page agree. Disclose the following in each store listing and privacy questionnaire, including [Chrome's disclosure review](https://developer.chrome.com/docs/webstore/program-policies/disclosure-requirements).

Auto-Intercept Downloads is on by default. For each eligible handoff, the extension can automatically send the download URL, filename, size, media type, referring page, browser user agent and cookies matching the target URL to the local app. This can happen before you confirm a download in the desktop app. Cookies can authorize access to a signed-in account.

The extension calls `cookies.getAll` for the target URL when preparing a handoff. Manual link, media and in-page batch requests can also include these headers. Media requests may include a page title. Passive detection keeps candidates in tab memory. Turn off Auto-Intercept Downloads in the extension popup to stop new automatic captures. The extension can still check prior handoffs by request ID.

Nexora communicates with the desktop app through `com.nexora.downloadmanager`. The app requests files from their source providers. It uses Windows DPAPI for persisted headers and pending confirmations. No analytics, telemetry or advertising data is sent to Nexora servers. Tell reviewers how to install the per-user desktop host and how to turn off automatic capture.

- `downloads` — Detect new downloads, pause eligible transfers and resume browser fallback. After desktop acceptance, cancel the browser transfer and remove its history entry.
- `nativeMessaging` — Send download requests and check queue and handoff status through the local Windows host.
- `alarms` — Recheck interrupted handoffs after the extension worker stops or restarts.
- `storage` — Keep local preferences, connection state, request IDs and recovery records so an interrupted handoff can be resolved.
- `webRequest` — Observe methods and redirects to avoid capturing known form submissions. Inspect response headers to identify media formats and sizes.
- `tabs` — Associate detected media with a tab, read its source address and title, and update its badge and progress display.
- `cookies` — Read cookies matching a download URL on demand so the desktop app can request files that require a signed-in session. This includes automatic capture.
- `contextMenus` — Offer commands for individual links, selected links and magnet links.
- `<all_urls>` — Support download and media detection, matching cookies and in-page controls across sites and frames, including separate file and media hosts.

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
