package speedtest

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"net"
	"testing"
	"time"
)

// startLocalServer 起一个本地 TCP 监听器,返回其地址(端口动态分配)。
func startLocalServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	return ln.Addr().String()
}

func TestTCPLatency(t *testing.T) {
	addr := startLocalServer(t)
	ip, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	lat, err := tcpLatency(ip, port, 2*time.Second, 3)
	if err != nil {
		t.Fatal(err)
	}
	// 本地回环延迟通常 <1ms,取整后可能为 0;只验证连接成功且非负
	if lat < 0 {
		t.Errorf("延迟应为非负数, got %d", lat)
	}
}

func TestTCPLatencyFailure(t *testing.T) {
	// 192.0.2.0/24 为文档保留段,本机不可达,应失败
	_, err := tcpLatency("192.0.2.1", "443", 300*time.Millisecond, 1)
	if err == nil {
		t.Error("不可达 IP 应测速失败")
	}
}

func TestCertCoversDomain(t *testing.T) {
	cases := []struct {
		name   string
		cert   *x509.Certificate
		domain string
		want   bool
	}{
		{"exact SAN", &x509.Certificate{DNSNames: []string{"github.com"}}, "github.com", true},
		{"wildcard single label", &x509.Certificate{DNSNames: []string{"*.docker.io"}}, "auth.docker.io", true},
		{"wildcard not multi label", &x509.Certificate{DNSNames: []string{"*.docker.io"}}, "a.b.docker.io", false},
		{"wildcard not apex", &x509.Certificate{DNSNames: []string{"*.docker.io"}}, "docker.io", false},
		{"suffix trap", &x509.Certificate{DNSNames: []string{"*.docker.io"}}, "evildocker.io", false},
		{"wrong domain", &x509.Certificate{DNSNames: []string{"example.com"}}, "github.com", false},
		{"common name fallback", &x509.Certificate{Subject: pkix.Name{CommonName: "hub.docker.com"}}, "hub.docker.com", true},
		{"nil cert", nil, "github.com", false},
	}
	for _, c := range cases {
		if got := certCoversDomain(c.cert, c.domain); got != c.want {
			t.Errorf("%s: certCoversDomain(%q) = %v, want %v", c.name, c.domain, got, c.want)
		}
	}
}
