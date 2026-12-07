package ipc

// NativeHostName is the Native Messaging host identifier shared across all browsers.
const NativeHostName = "com.nexora.downloadmanager"

// Store extension IDs and Firefox add-on IDs.
// Leave Chrome/Edge store IDs empty until published to the Chrome Web Store / Edge Add-ons.
const (
	ChromeStoreExtensionID = ""
	EdgeStoreExtensionID   = ""

	FirefoxAddonID       = "nexora@dilshanlahiru.com"
	LegacyFirefoxAddonID = "nexora@nexora-dl.org"
)

// BrowserKind describes the manifest format and registry flavor of a browser.
type BrowserKind string

const (
	BrowserKindChromium BrowserKind = "chromium"
	BrowserKindEdge     BrowserKind = "edge"
	BrowserKindFirefox  BrowserKind = "firefox"
)

// BrowserTarget defines a supported Windows browser and its HKCU NativeMessagingHosts key.
type BrowserTarget struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Kind       BrowserKind `json:"kind"`
	RegistryHK string      `json:"registry_key"`
}

// SupportedBrowsers lists all 7 supported Windows browsers using HKCU (zero admin required).
var SupportedBrowsers = []BrowserTarget{
	{
		ID:         "chrome",
		Name:       "Google Chrome",
		Kind:       BrowserKindChromium,
		RegistryHK: `Software\Google\Chrome\NativeMessagingHosts\` + NativeHostName,
	},
	{
		ID:         "edge",
		Name:       "Microsoft Edge",
		Kind:       BrowserKindEdge,
		RegistryHK: `Software\Microsoft\Edge\NativeMessagingHosts\` + NativeHostName,
	},
	{
		ID:         "brave",
		Name:       "Brave",
		Kind:       BrowserKindChromium,
		RegistryHK: `Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + NativeHostName,
	},
	{
		ID:         "vivaldi",
		Name:       "Vivaldi",
		Kind:       BrowserKindChromium,
		RegistryHK: `Software\Vivaldi\NativeMessagingHosts\` + NativeHostName,
	},
	{
		ID:         "opera",
		Name:       "Opera",
		Kind:       BrowserKindChromium,
		RegistryHK: `Software\Opera Software\NativeMessagingHosts\` + NativeHostName,
	},
	{
		ID:         "chromium",
		Name:       "Chromium",
		Kind:       BrowserKindChromium,
		RegistryHK: `Software\Chromium\NativeMessagingHosts\` + NativeHostName,
	},
	{
		ID:         "firefox",
		Name:       "Mozilla Firefox",
		Kind:       BrowserKindFirefox,
		RegistryHK: `Software\Mozilla\NativeMessagingHosts\` + NativeHostName,
	},
}
