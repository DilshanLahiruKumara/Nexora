// Package queue provides Nexora's persistent SQLite job queue, time-window
// scheduler, auto-categorization, download recipes, and post-queue power hooks.
package queue

import (
	"net/url"
	"path/filepath"
	"strings"
)

const (
	CategoryVideos    = "Videos"
	CategoryMusic     = "Music"
	CategoryPrograms  = "Programs"
	CategoryArchives  = "Archives"
	CategoryDocuments = "Documents"
	CategoryTorrents  = "Torrents"
	CategoryOther     = "Other"
)

// CategoryRule defines an editable auto-categorization and optional folder
// routing rule persisted in SQLite.
type CategoryRule struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Builtin      bool     `json:"builtin"`
	Extensions   []string `json:"extensions"`
	Domains      []string `json:"domains,omitempty"`
	SaveDir      string   `json:"save_dir,omitempty"`
	RememberPath bool     `json:"remember_path,omitempty"`
}

// BuiltinCategories returns Nexora's default IDM-parity category definitions.
func BuiltinCategories() []CategoryRule {
	return []CategoryRule{
		{
			ID:         "videos",
			Name:       CategoryVideos,
			Builtin:    true,
			Extensions: []string{".mp4", ".mkv", ".webm", ".avi", ".mov", ".flv", ".wmv", ".m4v", ".ts"},
		},
		{
			ID:         "music",
			Name:       CategoryMusic,
			Builtin:    true,
			Extensions: []string{".mp3", ".flac", ".wav", ".aac", ".ogg", ".m4a", ".opus", ".wma"},
		},
		{
			ID:         "programs",
			Name:       CategoryPrograms,
			Builtin:    true,
			Extensions: []string{".exe", ".msi", ".msix", ".appx", ".dmg", ".pkg", ".deb", ".rpm", ".appimage", ".iso", ".img"},
		},
		{
			ID:         "archives",
			Name:       CategoryArchives,
			Builtin:    true,
			Extensions: []string{".zip", ".rar", ".7z", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".zst"},
		},
		{
			ID:         "documents",
			Name:       CategoryDocuments,
			Builtin:    true,
			Extensions: []string{".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".txt", ".md", ".csv", ".epub"},
		},
		{
			ID:         "torrents",
			Name:       CategoryTorrents,
			Builtin:    true,
			Extensions: []string{".torrent"},
		},
		{
			ID:      "other",
			Name:    CategoryOther,
			Builtin: true,
		},
	}
}

var extCategoryMap = map[string]string{
	// Videos
	".mp4": CategoryVideos, ".mkv": CategoryVideos, ".webm": CategoryVideos,
	".avi": CategoryVideos, ".mov": CategoryVideos, ".flv": CategoryVideos,
	".wmv": CategoryVideos, ".m4v": CategoryVideos, ".ts": CategoryVideos,
	// Music / Audio
	".mp3": CategoryMusic, ".flac": CategoryMusic, ".wav": CategoryMusic,
	".aac": CategoryMusic, ".ogg": CategoryMusic, ".m4a": CategoryMusic,
	".opus": CategoryMusic, ".wma": CategoryMusic,
	// Programs / Installers / Images
	".exe": CategoryPrograms, ".msi": CategoryPrograms, ".msix": CategoryPrograms,
	".appx": CategoryPrograms, ".dmg": CategoryPrograms, ".pkg": CategoryPrograms,
	".deb": CategoryPrograms, ".rpm": CategoryPrograms, ".appimage": CategoryPrograms,
	".iso": CategoryPrograms, ".img": CategoryPrograms,
	// Archives
	".zip": CategoryArchives, ".rar": CategoryArchives, ".7z": CategoryArchives,
	".tar": CategoryArchives, ".gz": CategoryArchives, ".tgz": CategoryArchives,
	".bz2": CategoryArchives, ".xz": CategoryArchives, ".zst": CategoryArchives,
	// Documents
	".pdf": CategoryDocuments, ".doc": CategoryDocuments, ".docx": CategoryDocuments,
	".xls": CategoryDocuments, ".xlsx": CategoryDocuments, ".ppt": CategoryDocuments,
	".pptx": CategoryDocuments, ".txt": CategoryDocuments, ".md": CategoryDocuments,
	".csv": CategoryDocuments, ".epub": CategoryDocuments,
	// Torrents
	".torrent": CategoryTorrents,
}

// Categorize classifies a download into built-in categories based on extension
// and Content-Type.
func Categorize(filename, contentType string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	if cat, ok := extCategoryMap[ext]; ok {
		return cat
	}

	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch {
	case strings.HasPrefix(ct, "video/"):
		return CategoryVideos
	case strings.HasPrefix(ct, "audio/"):
		return CategoryMusic
	case strings.Contains(ct, "application/pdf"),
		strings.Contains(ct, "text/plain"),
		strings.Contains(ct, "text/csv"),
		strings.Contains(ct, "msword"),
		strings.Contains(ct, "officedocument"):
		return CategoryDocuments
	case strings.Contains(ct, "zip"),
		strings.Contains(ct, "x-tar"),
		strings.Contains(ct, "gzip"),
		strings.Contains(ct, "x-7z"),
		strings.Contains(ct, "x-rar"):
		return CategoryArchives
	case strings.Contains(ct, "x-msdownload"),
		strings.Contains(ct, "x-msi"),
		strings.Contains(ct, "x-iso9660-image"):
		return CategoryPrograms
	case strings.Contains(ct, "bittorrent"):
		return CategoryTorrents
	}
	return CategoryOther
}

// CategorizeWithRules matches user-editable extension/domain rules first,
// returning the category name and any remembered custom save directory.
func CategorizeWithRules(filename, rawURL, contentType string, rules []CategoryRule) (category string, rememberedSaveDir string) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	var host string
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		host = strings.ToLower(u.Hostname())
	}

	// Evaluate custom rules before built-ins so user overrides win.
	eval := func(wantBuiltin bool) (string, string, bool) {
		for _, r := range rules {
			if r.Builtin != wantBuiltin {
				continue
			}
			matched := false
			if ext != "" {
				for _, re := range r.Extensions {
					norm := strings.ToLower(strings.TrimSpace(re))
					if norm != "" && !strings.HasPrefix(norm, ".") {
						norm = "." + norm
					}
					if norm == ext {
						matched = true
						break
					}
				}
			}
			if !matched && host != "" {
				for _, d := range r.Domains {
					dom := strings.ToLower(strings.TrimSpace(d))
					if dom != "" && (host == dom || strings.HasSuffix(host, "."+dom) || strings.Contains(host, dom)) {
						matched = true
						break
					}
				}
			}
			if matched {
				dir := ""
				if r.RememberPath && strings.TrimSpace(r.SaveDir) != "" {
					dir = strings.TrimSpace(r.SaveDir)
				}
				return r.Name, dir, true
			}
		}
		return "", "", false
	}

	if cat, dir, ok := eval(false); ok {
		return cat, dir
	}
	if cat, dir, ok := eval(true); ok {
		return cat, dir
	}

	fallback := Categorize(filename, contentType)
	for _, r := range rules {
		if strings.EqualFold(r.Name, fallback) && r.RememberPath && strings.TrimSpace(r.SaveDir) != "" {
			return fallback, strings.TrimSpace(r.SaveDir)
		}
	}
	return fallback, ""
}
