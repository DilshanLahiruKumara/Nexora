# Code Signing, Reproducible Builds & SmartScreen Trust (`docs/SIGNING.md`)

Nexora ships **clean, un-packed, zero-CGO Go binaries** built without UPX or obfuscation so security scanners, package managers, and users can inspect every byte and reproduce official release builds identically.

---

## 1. Free Open-Source Code Signing via SignPath Foundation

Unsigned Windows installers and executables show a Microsoft Defender SmartScreen prompt until reputation builds up. Because Nexora is MIT-licensed open-source software, it qualifies for **free Authenticode code signing** through the [SignPath Foundation](https://signpath.org/terms).

### SignPath Onboarding Checklist
1. Ensure GitHub repository visibility is **Public**, license is **MIT (`LICENSE`)**, and maintainers are identifiable.
2. Apply for a free open-source organization at **signpath.io / SignPath Foundation**.
3. Configure SignPath trusted build source:
   - Artifact Source: GitHub Actions (`.github/workflows/release.yml`) using SignPath GitHub App OIDC (`signpath/github-action-submit-signing-request`).
   - Build Environment: Official `windows-latest` GitHub-hosted runner only (never developer laptops).
   - Signing Policy: Tag-triggered releases (`v*.*.*`) approved by a second maintainer before artifact promotion.
4. Sign these artifacts in order:
   - `bin/nexora.exe`
   - `bin/nexora-gui.exe`
   - `release/Nexora-Setup-v<version>-windows-amd64.exe` (compile Inno Setup *after* signing `.exe` files, then sign the setup executable itself).
5. Regenerate `release/SHA256SUMS.txt` after signing and attach to the GitHub Release alongside Sigstore/SignPath verification metadata.

---

## 2. Reproducible Local Build Verification

Official releases are compiled with `-trimpath` and `CGO_ENABLED=0` via `scripts/build-release.ps1` so contributors can verify the unsigned PE payloads match `release/SHA256SUMS.txt`:

```powershell
$env:CGO_ENABLED = "0"
.\scripts\build-release.ps1 -Version "1.0.0"
Get-Content .\release\SHA256SUMS.txt
```

Verification tips:
- Confirm `bin/nexora.exe` and `bin/nexora-gui.exe` match their pinned Go toolchain version in `go.mod`.
- Never apply UPX or runtime packers — UPX significantly increases false positives across heuristic AV engines.
- Confirm PE Subsystem for `bin/nexora-gui.exe` is `2` (`IMAGE_SUBSYSTEM_WINDOWS_GUI`) and `.rsrc` resource metadata matches `1.0.0.0`.

---

## 3. Microsoft Defender & SmartScreen False-Positive Submission

For unsigned pre-SignPath releases (or new release tags during SmartScreen reputation warm-up):
1. Submit the release binaries and `Nexora-Setup-v<version>-windows-amd64.exe` directly via the **Microsoft Security Intelligence** submission portal (`https://www.microsoft.com/en-us/wdsi/filesubmission`) choosing **"Software developer"** and stating **"False positive — open-source Go download manager built reproducibly from GitHub release tag"**.
2. Once SignPath EV/OV Authenticode signing is active, SmartScreen establishes trust rapidly per signed certificate identity across releases.
