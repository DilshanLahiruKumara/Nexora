package dialer

import (
	"reflect"
	"testing"

	"github.com/nexora-dl/nexora/internal/netif"
)

func TestParseCloudflareTraceIP(t *testing.T) {
	trace := "fl=21f104\nh=1.1.1.1\nip=203.0.113.42\nts=1700000000.123\nvisit_scheme=https\n"
	ip, err := parseCloudflareTraceIP(trace)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ip != "203.0.113.42" {
		t.Fatalf("got %q, want %q", ip, "203.0.113.42")
	}

	if _, err := parseCloudflareTraceIP("fl=21f104\nh=1.1.1.1\n"); err == nil {
		t.Fatalf("expected error when ip= line is missing")
	}
}

func TestParsePlainIP(t *testing.T) {
	ip, err := parsePlainIP("  198.51.100.7\r\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ip != "198.51.100.7" {
		t.Fatalf("got %q, want %q", ip, "198.51.100.7")
	}

	if _, err := parsePlainIP("<html>portal</html>"); err == nil {
		t.Fatalf("expected error on non-IP response")
	}
}

func TestDetectSharedPublicIPs(t *testing.T) {
	results := []ProbeResult{
		{Interface: netif.Interface{FriendlyName: "Ethernet"}, PublicIP: "203.0.113.10"},
		{Interface: netif.Interface{FriendlyName: "Wi-Fi"}, PublicIP: "203.0.113.10"},
		{Interface: netif.Interface{FriendlyName: "Ethernet 3"}, PublicIP: "198.51.100.22"},
		{Interface: netif.Interface{FriendlyName: "Ethernet 4"}, PublicIP: "", Error: "timeout"},
	}

	shared := DetectSharedPublicIPs(results)
	want := map[string][]string{
		"203.0.113.10": {"Ethernet", "Wi-Fi"},
	}
	if !reflect.DeepEqual(shared, want) {
		t.Fatalf("DetectSharedPublicIPs = %v, want %v", shared, want)
	}
}

func TestParseDoHJSON(t *testing.T) {
	raw := []byte(`{"Status":0,"Answer":[{"name":"cdn.example.com","type":5,"data":"edge.example.net"},{"name":"edge.example.net","type":1,"data":"172.66.0.218"},{"name":"edge.example.net","type":1,"data":"162.159.140.220"}]}`)
	ips, err := parseDoHJSON(raw)
	if err != nil {
		t.Fatalf("parseDoHJSON failed: %v", err)
	}
	if len(ips) != 2 || ips[0].String() != "172.66.0.218" || ips[1].String() != "162.159.140.220" {
		t.Fatalf("unexpected DoH IPs: %v", ips)
	}

	if _, err := parseDoHJSON([]byte(`{"Status":3}`)); err == nil {
		t.Fatalf("expected error on non-zero DNS status")
	}
}
