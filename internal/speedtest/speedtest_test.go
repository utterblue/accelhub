package speedtest

import (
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
