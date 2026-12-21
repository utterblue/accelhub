package collector

import (
	"net"
	"testing"
)

func TestValidPublicIPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"140.82.121.4", true},
		{"127.0.0.1", false},  // 回环
		{"10.0.0.1", false},   // 私有
		{"172.16.0.1", false}, // 私有
		{"172.32.0.1", true},
		{"192.168.1.1", false}, // 私有
		{"169.254.1.1", false}, // 链路本地
		{"100.64.0.1", false},  // CGNAT
		{"100.127.255.1", false},
		{"100.63.255.255", true},
		{"0.0.0.0", false},      // 未指定
		{"::1", false},          // IPv6
		{"2001:4860:4860::8888", false},
		{"not-an-ip", false},
		{"", false},
	}
	for _, c := range cases {
		if got := validPublicIPv4(net.ParseIP(c.ip)); got != c.want {
			t.Errorf("validPublicIPv4(%q) = %v, want %v", c.ip, got, c.want)
		}
	}
}
