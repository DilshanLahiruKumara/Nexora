package daemon

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

const dropFilesHeaderSize = 20

// BuildCFHDropPayload constructs the exact Win32 DROPFILES binary buffer
// (CF_HDROP = 15) with fWide = 1 and a UTF-16LE double-null terminated path.
func BuildCFHDropPayload(targetPath string) ([]byte, error) {
	cleaned := strings.TrimSpace(targetPath)
	if cleaned == "" {
		return nil, fmt.Errorf("file path is empty")
	}
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return nil, fmt.Errorf("resolve file path: %w", err)
	}

	u16 := utf16.Encode([]rune(absPath))
	// Single-file double-null termination: string NUL + list NUL.
	totalChars := len(u16) + 2
	buf := make([]byte, dropFilesHeaderSize+totalChars*2)

	// DROPFILES struct:
	// [0..3]   pFiles = 20
	// [4..11]  pt = (0, 0)
	// [12..15] fNC = 0
	// [16..19] fWide = 1
	binary.LittleEndian.PutUint32(buf[0:4], dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(buf[16:20], 1)

	off := dropFilesHeaderSize
	for _, c := range u16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], c)
		off += 2
	}
	return buf, nil
}

func validateExistingFile(path string) (string, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return "", fmt.Errorf("file path is empty")
	}
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("file not found: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("target path %q is a directory", absPath)
	}
	return absPath, nil
}
