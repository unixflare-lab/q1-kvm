package kvm

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestWifiAddressPrefersIPv4(t *testing.T) {
	cidr := func(s string) net.Addr {
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		return &net.IPNet{IP: ip, Mask: n.Mask}
	}
	v6 := []net.Addr{cidr("fe80::1/64"), cidr("2001:db8::5/64")}
	calls := 0
	got, err := waitWifiAddress(context.Background(), 5*time.Second, func() []net.Addr {
		if calls++; calls < 3 {
			return v6
		}
		return append(v6, cidr("192.0.2.7/24"))
	})
	if err != nil || got != "http://192.0.2.7/" {
		t.Fatalf("IPv4 after IPv6: %q %v", got, err)
	}
	got, err = waitWifiAddress(context.Background(), 300*time.Millisecond, func() []net.Addr { return v6 })
	if err != nil || got != "http://[2001:db8::5]/" {
		t.Fatalf("IPv6 only: %q %v", got, err)
	}
	if got, err = waitWifiAddress(context.Background(), 300*time.Millisecond, func() []net.Addr { return v6[:1] }); err == nil {
		t.Fatalf("link-local address accepted: %q", got)
	}
}
