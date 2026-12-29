package main

import "testing"

func TestFormatBytes(t *testing.T) {
	for in, want := range map[int64]string{
		-1:                "unknown",
		0:                 "0 B",
		1023:              "1023 B",
		1024:              "1 KB",
		1536:              "1.5 KB",
		10 * 1024:         "10 KB",
		105 * 1024 * 1024: "105 MB",
		1024*1024 - 1:     "1 MB",
		1288490189:        "1.2 GB",
		3 * 1099511627776: "3 TB",
	} {
		if got := formatBytes(in); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", in, got, want)
		}
	}
}
