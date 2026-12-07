//go:build windows

package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestJournalWALAndCRC32CTornWriteDetection(t *testing.T) {
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "sample.bin")
	tempPath := TempPathFor(finalPath)
	dbPath := JournalPathFor(finalPath)
	dlID := DownloadID("https://example.com/sample.bin", finalPath)

	j, err := OpenJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer j.Close()

	const blockSize = 64 * 1024
	const totalSize = 4 * blockSize
	rec := DownloadRecord{
		ID:            dlID,
		URL:           "https://example.com/sample.bin",
		FinalPath:     finalPath,
		TempPath:      tempPath,
		ExpectedSize:  totalSize,
		BlockSize:     blockSize,
		ETag:          `"v1"`,
		SupportsRange: true,
		State:         StateActive,
	}
	if err := j.SaveDownload(rec); err != nil {
		t.Fatalf("SaveDownload: %v", err)
	}

	partFile, err := os.OpenFile(tempPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("OpenFile part: %v", err)
	}

	payload := make([]byte, totalSize)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	writer := NewCoalescingWriter(dlID, partFile, j, 4)
	for i := int64(0); i < 4; i++ {
		off := i * blockSize
		blk := append([]byte(nil), payload[off:off+blockSize]...)
		if err := writer.WriteBlock(context.Background(), BlockWrite{
			BlockIndex: i,
			Offset:     off,
			Data:       blk,
			IfaceID:    "Wi-Fi",
		}); err != nil {
			t.Fatalf("WriteBlock(%d): %v", i, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close: %v", err)
	}

	// Simulate a torn write corrupting 1 byte inside block 2.
	fCheck, err := os.OpenFile(tempPath, os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("reopen part: %v", err)
	}
	var one [1]byte
	corruptOff := int64(2*blockSize + 123)
	if _, err := fCheck.ReadAt(one[:], corruptOff); err != nil {
		t.Fatalf("ReadAt: %v", err)
	}
	one[0] ^= 0xFF
	if _, err := fCheck.WriteAt(one[:], corruptOff); err != nil {
		t.Fatalf("WriteAt corrupt: %v", err)
	}
	if err := fCheck.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	valid, corrupted, err := j.VerifyBlocks(dlID, fCheck)
	if err != nil {
		t.Fatalf("VerifyBlocks: %v", err)
	}
	if len(valid) != 3 {
		t.Fatalf("expected 3 valid blocks, got %d", len(valid))
	}
	if len(corrupted) != 1 || corrupted[0].BlockIndex != 2 {
		t.Fatalf("expected only block 2 corrupted, got %+v", corrupted)
	}

	remaining, err := j.LoadCompletedBlocks(dlID)
	if err != nil {
		t.Fatalf("LoadCompletedBlocks: %v", err)
	}
	if len(remaining) != 3 {
		t.Fatalf("expected 3 remaining blocks in journal after pruning block 2, got %d", len(remaining))
	}
	for _, b := range remaining {
		if b.BlockIndex == 2 {
			t.Fatalf("block 2 should have been deleted from journal")
		}
	}
	_ = fCheck.Close()

	// Verify AtomicFinalize & RemoveSidecarFiles.
	if err := AtomicFinalize(tempPath, finalPath); err != nil {
		t.Fatalf("AtomicFinalize: %v", err)
	}
	if err := j.Close(); err != nil {
		t.Fatalf("journal.Close: %v", err)
	}
	if err := RemoveSidecarFiles(dbPath); err != nil {
		t.Fatalf("RemoveSidecarFiles: %v", err)
	}

	got, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("ReadFile final: %v", err)
	}
	if len(got) != totalSize || bytes.Equal(got, payload) {
		t.Fatalf("unexpected final file size/contents (len=%d)", len(got))
	}
}

func TestResolveFilenameRFC6266AndSanitize(t *testing.T) {
	tests := []struct {
		name string
		url  string
		cd   string
		want string
	}{
		{
			name: "rfc6266 utf8 filename*",
			url:  "https://cdn.example.com/dl?id=1",
			cd:   `attachment; filename="fallback.zip"; filename*=UTF-8''Nexora%20Build%20v1.zip`,
			want: "Nexora Build v1.zip",
		},
		{
			name: "illegal windows characters",
			url:  "https://cdn.example.com/dl",
			cd:   `attachment; filename="bad:name*with?chars<1>.tar.gz"`,
			want: "bad_name_with_chars_1_.tar.gz",
		},
		{
			name: "reserved windows device name",
			url:  "https://cdn.example.com/CON.txt",
			cd:   "",
			want: "_CON.txt",
		},
		{
			name: "url fallback unescaped",
			url:  "https://cdn.example.com/files/ubuntu%2024.04.iso?token=abc",
			cd:   "",
			want: "ubuntu 24.04.iso",
		},
		{
			name: "github release response-content-disposition overrides uuid path",
			url:  "https://release-assets.githubusercontent.com/github-production-release-asset/12345/0f08bf78-f20b-4f98-be75-193f4dc74c4f?X-Amz-Signature=deadbeef&response-content-disposition=attachment%3B%20filename%3Dnexora-v1.2.0-windows-amd64-portable.zip",
			cd:   "",
			want: "nexora-v1.2.0-windows-amd64-portable.zip",
		},
		{
			name: "query filename fallback",
			url:  "https://cdn.example.com/download/blob-9999?filename=setup-installer.exe",
			cd:   "",
			want: "setup-installer.exe",
		},
		{
			name: "query file fallback",
			url:  "https://cdn.example.com/dl?file=archive%20v2.tar.gz",
			cd:   "",
			want: "archive v2.tar.gz",
		},
		{
			name: "header overrides query and uuid path",
			url:  "https://release-assets.githubusercontent.com/0f08bf78-f20b-4f98-be75-193f4dc74c4f?filename=query.zip",
			cd:   `attachment; filename="header-wins.zip"`,
			want: "header-wins.zip",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveFilename(tc.url, tc.cd); got != tc.want {
				t.Fatalf("ResolveFilename(%q, %q) = %q, want %q", tc.url, tc.cd, got, tc.want)
			}
		})
	}

	// Browser hint priority tests
	ghURL := "https://release-assets.githubusercontent.com/asset/0f08bf78-f20b-4f98-be75-193f4dc74c4f?response-content-disposition=attachment%3B%20filename%3Dnexora-v1.2.0-windows-amd64-portable.zip"
	if got := ResolveFilenameWithHint(ghURL, "", "0f08bf78-f20b-4f98-be75-193f4dc74c4f"); got != "nexora-v1.2.0-windows-amd64-portable.zip" {
		t.Fatalf("ResolveFilenameWithHint github opaque hint = %q", got)
	}
	if got := ResolveFilenameWithHint("https://cdn.example.com/0f08bf78-f20b-4f98-be75-193f4dc74c4f", "", "browser-suggested.mkv"); got != "browser-suggested.mkv" {
		t.Fatalf("ResolveFilenameWithHint browser hint fallback = %q", got)
	}
	if !LooksLikeOpaqueFilename("0f08bf78-f20b-4f98-be75-193f4dc74c4f") || !LooksLikeOpaqueFilename("download.bin") {
		t.Fatalf("expected UUID and download.bin to be detected as opaque filenames")
	}
	if LooksLikeOpaqueFilename("nexora-v1.2.0-windows-amd64-portable.zip") {
		t.Fatalf("did not expect real zip filename to be flagged opaque")
	}
}

func TestCheckDiskSpaceAndSleepGuard(t *testing.T) {
	dir := t.TempDir()
	if err := CheckDiskSpaceAndFS(dir, 1024*1024); err != nil {
		t.Fatalf("CheckDiskSpaceAndFS(1MB) failed: %v", err)
	}
	if err := CheckDiskSpaceAndFS(dir, 1<<60); err == nil {
		t.Fatalf("expected CheckDiskSpaceAndFS to fail for 1 EiB")
	}

	sg := NewSleepGuard()
	sg.Acquire()
	sg.Acquire() // idempotent
	sg.Release()
	sg.Release() // idempotent
}
