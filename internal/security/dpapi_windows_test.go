//go:build windows

package security

import (
	"bytes"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

func TestDPAPIProtectUnprotectRoundTrip(t *testing.T) {
	secret := []byte("session=super-secret-cookie-value; token=xyz123")
	cipher, err := Protect(secret)
	if err != nil {
		t.Fatalf("Protect failed: %v", err)
	}
	if bytes.Equal(cipher, secret) || bytes.Contains(cipher, []byte("super-secret")) {
		t.Fatalf("ciphertext must not contain plaintext")
	}

	plain, err := Unprotect(cipher)
	if err != nil {
		t.Fatalf("Unprotect failed: %v", err)
	}
	if !bytes.Equal(plain, secret) {
		t.Fatalf("round-trip mismatch: got %q want %q", plain, secret)
	}

	// Empty input returns nil cleanly.
	if empty, err := Protect(nil); err != nil || len(empty) != 0 {
		t.Fatalf("Protect(nil) = (%v, %v), want (nil, nil)", empty, err)
	}

	// Corrupted ciphertext must fail decryption.
	corrupted := append([]byte(nil), cipher...)
	corrupted[len(corrupted)/2] ^= 0xFF
	if _, err := Unprotect(corrupted); err == nil {
		t.Fatalf("expected Unprotect to fail on corrupted ciphertext")
	}
}

func TestProtectHeadersAndRedactHeaders(t *testing.T) {
	headers := map[string]string{
		"Cookie":        "SID=abc123; HSID=def456",
		"Authorization": "Bearer secret-jwt-token",
		"Referer":       "https://example.com/files",
		"User-Agent":    "Mozilla/5.0",
	}

	enc, err := ProtectHeaders(headers)
	if err != nil {
		t.Fatalf("ProtectHeaders: %v", err)
	}
	if strings.Contains(enc, "abc123") || strings.Contains(enc, "secret-jwt-token") {
		t.Fatalf("encoded headers leaked plaintext secrets")
	}
	if _, bErr := base64.StdEncoding.DecodeString(enc); bErr != nil {
		t.Fatalf("ProtectHeaders must return valid base64: %v", bErr)
	}

	dec, err := UnprotectHeaders(enc)
	if err != nil {
		t.Fatalf("UnprotectHeaders: %v", err)
	}
	if !reflect.DeepEqual(dec, headers) {
		t.Fatalf("UnprotectHeaders mismatch: got %+v want %+v", dec, headers)
	}

	redacted := RedactHeaders(headers)
	if redacted["Cookie"] != "[REDACTED]" || redacted["Authorization"] != "[REDACTED]" {
		t.Fatalf("sensitive headers were not redacted: %+v", redacted)
	}
	if redacted["Referer"] != headers["Referer"] || redacted["User-Agent"] != headers["User-Agent"] {
		t.Fatalf("non-sensitive headers should remain intact: %+v", redacted)
	}
	if !HasAuthHeaders(headers) {
		t.Fatalf("expected HasAuthHeaders=true")
	}
}
