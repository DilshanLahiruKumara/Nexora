//go:build windows

// Package security provides Windows DPAPI secret encryption and sensitive HTTP
// header redaction so persisted cookies and authorization headers are never
// stored in plaintext or leaked in logs/APIs.
package security

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cryptProtectUIForbidden uint32 = 0x01

// Protect encrypts plaintext using the current Windows user's DPAPI key.
func Protect(plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return nil, nil
	}

	inBlob := windows.DataBlob{
		Size: uint32(len(plaintext)),
		Data: &plaintext[0],
	}
	var outBlob windows.DataBlob

	err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, cryptProtectUIForbidden, &outBlob)
	runtime.KeepAlive(plaintext)
	if err != nil {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	if outBlob.Data == nil || outBlob.Size == 0 {
		return nil, nil
	}
	defer func() {
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	}()

	out := make([]byte, int(outBlob.Size))
	copy(out, unsafe.Slice(outBlob.Data, int(outBlob.Size)))
	return out, nil
}

// Unprotect decrypts ciphertext previously encrypted by Protect on the same
// Windows user account.
func Unprotect(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return nil, nil
	}

	inBlob := windows.DataBlob{
		Size: uint32(len(ciphertext)),
		Data: &ciphertext[0],
	}
	var outBlob windows.DataBlob

	err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, cryptProtectUIForbidden, &outBlob)
	runtime.KeepAlive(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	if outBlob.Data == nil || outBlob.Size == 0 {
		return nil, nil
	}
	defer func() {
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	}()

	out := make([]byte, int(outBlob.Size))
	copy(out, unsafe.Slice(outBlob.Data, int(outBlob.Size)))
	return out, nil
}

// ProtectHeaders serializes headers to JSON, encrypts with DPAPI, and returns a
// base64 ciphertext string safe for SQLite persistence.
func ProtectHeaders(headers map[string]string) (string, error) {
	if len(headers) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(headers)
	if err != nil {
		return "", fmt.Errorf("marshal headers: %w", err)
	}
	enc, err := Protect(raw)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

// UnprotectHeaders decodes base64 + DPAPI ciphertext back into HTTP headers.
func UnprotectHeaders(encoded string) (map[string]string, error) {
	if encoded == "" {
		return nil, nil
	}
	cipherBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode header base64: %w", err)
	}
	plain, err := Unprotect(cipherBytes)
	if err != nil {
		return nil, err
	}
	var out map[string]string
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("unmarshal decrypted headers: %w", err)
	}
	return out, nil
}

// ProtectString encrypts a UTF-8 secret with the current Windows user's DPAPI
// key and returns a base64 ciphertext string safe for SQLite storage.
func ProtectString(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	enc, err := Protect([]byte(plaintext))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

// UnprotectString decodes a base64 DPAPI ciphertext string back to plaintext.
func UnprotectString(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	cipherBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode secret base64: %w", err)
	}
	plain, err := Unprotect(cipherBytes)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
