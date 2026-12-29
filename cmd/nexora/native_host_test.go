package main

import (
	"testing"
)

func TestIsBrowserNativeHostInvocation(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		isPipe bool
		want   bool
	}{
		{"empty", nil, true, false},
		{"explicit --native", []string{"--native"}, false, true},
		{"explicit native-host", []string{"native-host"}, false, true},
		{"chrome direct origin piped", []string{"chrome-extension://acndbinkfmakejpabikfkhhbmmbbicii/", "--parent-window=123"}, true, true},
		{"edge direct origin piped", []string{"extension://odpeamgoacnacdcoejdfdecohgjpmafm/"}, true, true},
		{"firefox manifest + addon id piped", []string{`C:\Users\Test\AppData\Local\Nexora\native-host\com.nexora.downloadmanager.firefox.json`, "nexora@dilshanlahiru.com"}, true, true},
		{"chrome origin ignored on tty", []string{"chrome-extension://acndbinkfmakejpabikfkhhbmmbbicii/"}, false, false},
		{"normal cli probe", []string{"probe", "--json"}, true, false},
		{"normal cli download", []string{"download", "https://example.test/a.zip"}, true, false},
		{"normal cli daemon", []string{"daemon"}, false, false},
	}
	for _, tc := range cases {
		if got := isBrowserNativeHostInvocation(tc.args, tc.isPipe); got != tc.want {
			t.Errorf("%s: isBrowserNativeHostInvocation(%v, %v) = %v, want %v", tc.name, tc.args, tc.isPipe, got, tc.want)
		}
	}
}

func TestParseNativeHostArgsIgnoresBrowserArgs(t *testing.T) {
	pipe, help, err := parseNativeHostArgs([]string{
		"chrome-extension://acndbinkfmakejpabikfkhhbmmbbicii/",
		"--parent-window=42",
	})
	if err != nil || help || pipe == "" {
		t.Fatalf("chrome args failed: pipe=%q help=%v err=%v", pipe, help, err)
	}

	pipe2, help2, err2 := parseNativeHostArgs([]string{
		"--native",
		"--pipe=\\\\.\\pipe\\nexora-custom",
		"nexora@dilshanlahiru.com",
	})
	if err2 != nil || help2 || pipe2 != `\\.\pipe\nexora-custom` {
		t.Fatalf("custom pipe args failed: pipe=%q help=%v err=%v", pipe2, help2, err2)
	}

	_, help3, err3 := parseNativeHostArgs([]string{"--native", "--help"})
	if err3 != nil || !help3 {
		t.Fatalf("expected help=true err=nil, got help=%v err=%v", help3, err3)
	}
}
