package media

import (
	"net/http"
	"strings"
	"testing"
)

func TestSegmentRangeBounds(t *testing.T) {
	for _, tc := range []struct {
		status int
		cr     string
		n      int64
		body   string
		ok     bool
	}{
		{206, "bytes 3-5/10", 3, "abc", true}, {200, "bytes 3-5/10", 3, "abc", false}, {206, "bytes 3-6/10", 3, "abc", false}, {206, "bytes 2-4/10", 3, "abc", false}, {206, "bytes 3-5/5", 3, "abc", false}, {206, "bytes 3-5/10", -1, "ab", false}, {206, "bytes 3-5/10", -1, "abcd", false}, {206, "bytes 3-5/10", 4, "abc", false},
	} {
		resp := &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Range": {tc.cr}}, ContentLength: tc.n}
		_, err := readSegment(resp, strings.NewReader(tc.body), MediaSegment{ByteStart: 3, ByteLength: 3}, 32)
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
func TestExclusiveMediaStage(t *testing.T) {
	dir := t.TempDir()
	a, unlock, err := OpenStage(dir, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, release, err := OpenStage(dir, "one"); err == nil {
		release(false)
		t.Fatal("stage shared")
	}
	b, release, err := OpenStage(dir, "two")
	if err != nil || a == b {
		t.Fatal(err, a, b)
	}
	release(true)
	unlock(false)
	again, release, err := OpenStage(dir, "one")
	if err != nil || again != a {
		t.Fatal(err, again)
	}
	release(true)
}
