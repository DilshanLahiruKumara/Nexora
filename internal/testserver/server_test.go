package testserver

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

func TestSynthFillRangeUnalignedInvariance(t *testing.T) {
	const size = 256*1024 + 37
	full := make([]byte, size)
	FillRange(0x123456, 0, full)

	// Verify unaligned slices match full byte-for-byte.
	ranges := [][2]int64{
		{0, 13},
		{13, 1024},
		{1024, 65537},
		{65537, 131073},
		{131073, size},
	}
	for _, rg := range ranges {
		part := make([]byte, rg[1]-rg[0])
		FillRange(0x123456, rg[0], part)
		if !bytes.Equal(part, full[rg[0]:rg[1]]) {
			t.Fatalf("FillRange mismatch on [%d:%d]", rg[0], rg[1])
		}
	}
}

func TestChaosServerRangeAndIPBoundRedirects(t *testing.T) {
	srv := New(ChaosConfig{
		Size:                   1024 * 1024,
		IPBoundSignedRedirects: true,
	})
	defer srv.Close()

	client := &http.Client{}
	reqA, _ := http.NewRequest(http.MethodGet, srv.FileURL(), nil)
	reqA.Header.Set("X-Nexora-Client-ID", "iface-A")
	reqA.Header.Set("Range", "bytes=0-1023")

	respA, err := client.Do(reqA)
	if err != nil {
		t.Fatalf("client A request: %v", err)
	}
	bodyA, _ := io.ReadAll(respA.Body)
	respA.Body.Close()
	if respA.StatusCode != http.StatusPartialContent || len(bodyA) != 1024 {
		t.Fatalf("client A status=%d len=%d", respA.StatusCode, len(bodyA))
	}

	// Reusing client A's signed redirect URL from client B must return 403.
	signedURL := respA.Request.URL.String()
	reqB, _ := http.NewRequest(http.MethodGet, signedURL, nil)
	reqB.Header.Set("X-Nexora-Client-ID", "iface-B")
	reqB.Header.Set("Range", "bytes=0-1023")
	respB, err := client.Do(reqB)
	if err != nil {
		t.Fatalf("client B request: %v", err)
	}
	respB.Body.Close()
	if respB.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for mismatched client ID on signed URL, got %d", respB.StatusCode)
	}
}
