//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const nativeHostName = "com.nexora.downloadmanager"

var hkcuNativeHostKeys = map[string]string{
	"chrome":  `Software\Google\Chrome\NativeMessagingHosts\` + nativeHostName,
	"edge":    `Software\Microsoft\Edge\NativeMessagingHosts\` + nativeHostName,
	"firefox": `Software\Mozilla\NativeMessagingHosts\` + nativeHostName,
}

type nativeMessagingManifest struct {
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Path              string   `json:"path"`
	Type              string   `json:"type"`
	AllowedOrigins    []string `json:"allowed_origins,omitempty"`
	AllowedExtensions []string `json:"allowed_extensions,omitempty"`
}

func nativeHostInstallDir() (string, error) {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		var err error
		base, err = os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("resolve LOCALAPPDATA: %w", err)
		}
	}
	return filepath.Join(base, "Nexora", "native-host"), nil
}

func runInstallNativeHost(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install-native-host", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		chromeID    string
		edgeID      string
		firefoxID   string
		allBrowsers bool
		exeOverride string
	)

	fs.StringVar(&chromeID, "chrome-id", "", "Chrome unpacked/Web Store extension ID (32-char lowercase ID)")
	fs.StringVar(&edgeID, "edge-id", "", "Microsoft Edge extension ID")
	fs.StringVar(&firefoxID, "firefox-id", "nexora@nexora-dl.org", "Firefox Gecko add-on ID")
	fs.BoolVar(&allBrowsers, "all-browsers", false, "Install manifests for Chrome, Edge (using provided IDs), and Firefox")
	fs.StringVar(&exeOverride, "exe", "", "Path to nexora.exe (defaults to current executable)")

	var firefoxFlagExplicit bool
	for _, a := range args {
		if a == "--firefox-id" || a == "-firefox-id" || strings.HasPrefix(a, "--firefox-id=") || strings.HasPrefix(a, "-firefox-id=") {
			firefoxFlagExplicit = true
		}
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	chromeID = strings.TrimSpace(chromeID)
	edgeID = strings.TrimSpace(edgeID)
	firefoxID = strings.TrimSpace(firefoxID)

	if chromeID == "" && edgeID == "" && !firefoxFlagExplicit && !allBrowsers {
		fmt.Fprintln(stderr, "error: specify at least one browser target (--chrome-id <id>, --edge-id <id>, --firefox-id <id>, or --all-browsers)")
		return 2
	}

	exePath := strings.TrimSpace(exeOverride)
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			fmt.Fprintf(stderr, "error locating executable: %v\n", err)
			return 1
		}
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		fmt.Fprintf(stderr, "error resolving executable path: %v\n", err)
		return 1
	}

	installDir, err := nativeHostInstallDir()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "error creating directory %s: %v\n", installDir, err)
		return 1
	}

	// Wrapper script launches nexora.exe --native reliably regardless of spaces in path.
	wrapperPath := filepath.Join(installDir, "nexora-native-host.cmd")
	wrapperBody := fmt.Sprintf("@echo off\r\n\"%s\" --native %%*\r\n", absExe)
	if err := os.WriteFile(wrapperPath, []byte(wrapperBody), 0o755); err != nil {
		fmt.Fprintf(stderr, "error writing wrapper script: %v\n", err)
		return 1
	}

	var allowedOrigins []string
	if chromeID != "" {
		allowedOrigins = append(allowedOrigins, fmt.Sprintf("chrome-extension://%s/", chromeID))
	}
	if edgeID != "" {
		allowedOrigins = append(allowedOrigins, fmt.Sprintf("chrome-extension://%s/", edgeID))
	}

	if len(allowedOrigins) > 0 {
		chromiumManifest := nativeMessagingManifest{
			Name:           nativeHostName,
			Description:    "Nexora Download Manager Native Messaging Host",
			Path:           wrapperPath,
			Type:           "stdio",
			AllowedOrigins: allowedOrigins,
		}
		chromiumPath := filepath.Join(installDir, nativeHostName+".chromium.json")
		raw, _ := json.MarshalIndent(chromiumManifest, "", "  ")
		if err := os.WriteFile(chromiumPath, append(raw, '\n'), 0o644); err != nil {
			fmt.Fprintf(stderr, "error writing Chromium manifest: %v\n", err)
			return 1
		}

		if chromeID != "" || allBrowsers {
			if err := setHKCUNativeHostKey(hkcuNativeHostKeys["chrome"], chromiumPath); err != nil {
				fmt.Fprintf(stderr, "error writing HKCU Chrome registry key: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Registered HKCU\\%s -> %s\n", hkcuNativeHostKeys["chrome"], chromiumPath)
		}
		if edgeID != "" || allBrowsers {
			if err := setHKCUNativeHostKey(hkcuNativeHostKeys["edge"], chromiumPath); err != nil {
				fmt.Fprintf(stderr, "error writing HKCU Edge registry key: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Registered HKCU\\%s -> %s\n", hkcuNativeHostKeys["edge"], chromiumPath)
		}
	}

	if (firefoxFlagExplicit || allBrowsers) && firefoxID != "" {
		firefoxManifest := nativeMessagingManifest{
			Name:              nativeHostName,
			Description:       "Nexora Download Manager Native Messaging Host",
			Path:              wrapperPath,
			Type:              "stdio",
			AllowedExtensions: []string{firefoxID},
		}
		firefoxPath := filepath.Join(installDir, nativeHostName+".firefox.json")
		raw, _ := json.MarshalIndent(firefoxManifest, "", "  ")
		if err := os.WriteFile(firefoxPath, append(raw, '\n'), 0o644); err != nil {
			fmt.Fprintf(stderr, "error writing Firefox manifest: %v\n", err)
			return 1
		}
		if err := setHKCUNativeHostKey(hkcuNativeHostKeys["firefox"], firefoxPath); err != nil {
			fmt.Fprintf(stderr, "error writing HKCU Firefox registry key: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Registered HKCU\\%s -> %s\n", hkcuNativeHostKeys["firefox"], firefoxPath)
	}

	fmt.Fprintf(stdout, "Native Messaging Host wrapper installed at %s (HKCU only, zero Admin privileges required).\n", wrapperPath)
	return 0
}

func runUninstallNativeHost(_ []string, stdout, stderr io.Writer) int {
	for browser, subKey := range hkcuNativeHostKeys {
		err := registry.DeleteKey(registry.CURRENT_USER, subKey)
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			fmt.Fprintf(stderr, "warning: could not remove HKCU\\%s (%s): %v\n", subKey, browser, err)
			continue
		}
		if err == nil {
			fmt.Fprintf(stdout, "Removed HKCU\\%s\n", subKey)
		}
	}

	if installDir, err := nativeHostInstallDir(); err == nil {
		if rmErr := os.RemoveAll(installDir); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			fmt.Fprintf(stderr, "warning: could not remove %s: %v\n", installDir, rmErr)
		} else {
			fmt.Fprintf(stdout, "Removed %s\n", installDir)
		}
	}
	fmt.Fprintln(stdout, "Nexora Native Messaging Host uninstalled.")
	return 0
}

func setHKCUNativeHostKey(subKey, manifestPath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, subKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("", manifestPath)
}
