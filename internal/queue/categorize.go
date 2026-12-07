// Package queue provides Nexora's persistent SQLite job queue, time-window
// scheduler, auto-categorization, download recipes, and post-queue power hooks.
package queue

import (
	"path/filepath"
	"strings"
)

const (
	CategoryVideos    = "Videos"
	CategoryMusic     = "Music"
	CategoryPrograms  = "Programs"
	CategoryArchives  = "Archives"
	CategoryDocuments = "Documents"
	CategoryOther     = "Other"
)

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
}

// Categorize classifies a download into Videos, Music, Programs, Archives,
// Documents, or Other based on filename extension and optional Content-Type.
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
	}
	return CategoryOther
}
