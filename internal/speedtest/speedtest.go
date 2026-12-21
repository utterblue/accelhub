// Package speedtest 并发测速引擎。
//
// 流程:候选 IP → TCP 443 握手测延迟(超时 2s,每 IP 测 3 次取中位数)
// → Top5 做 TLS 握手 + HTTP 验证 → 每域名选 Top1 为 BestIP、Top2 为备用。
// 测速只建立连接、不上传任何业务数据,安全无副作用。
package speedtest

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Result 单域名测速结果。
type Result struct {
	Domain   string
	BestIP   string
	BackupIP string // 第二名,未写入 hosts,供故障切换
	Latency  int    // BestIP 的中位延迟(毫秒)
}

// tcpLatency 对单个 IP 做 TCP 443 握手,attempts 次取中位延迟(毫秒)。
func tcpLatency(ip, port string, timeout time.Duration, attempts int) (int, error) {
	if attempts < 1 {
		attempts = 1
	}
	lats := make([]int, 0, attempts)
	for i := 0; i < attempts; i++ {
		start := time.Now()
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, port), timeout)
		if err != nil {
			return 0, fmt.Errorf("tcp %s: %w", ip, err)
		}
		conn.Close()
		lats = append(lats, int(time.Since(start).Milliseconds()))
	}
	sort.Ints(lats)
	return lats[len(lats)/2], nil // 中位数
}

// tlsOK 验证 IP 确实承载该域名的 TLS 服务:
// 强制拨号到 ip,但以 domain 作为 SNI;要求 HTTP 状态非 5xx 且
// 证书 SAN 覆盖目标域名 —— 排除"CDN 边缘 IP 恰好回 200/404 但证书
// 不含目标域名"的错配(该错配会导致浏览器证书错误或打不开页面)。
func tlsOK(domain, ip string) bool {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip, "443"))
		},
		TLSClientConfig: &tls.Config{ServerName: domain},
	}
	client := &http.Client{Transport: transport, Timeout: 6 * time.Second}
	req, err := http.NewRequest(http.MethodHead, "https://"+domain+"/", nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode >= 500 {
		return false // 5xx:服务异常
	}
	// 证书必须覆盖目标域名,否则是 CDN 边缘错配
	if res.TLS == nil || len(res.TLS.PeerCertificates) == 0 {
		return false
	}
	cert := res.TLS.PeerCertificates[0]
	for _, name := range cert.DNSNames {
		if name == domain {
			return true
		}
		// 通配符证书:*.docker.io 覆盖 auth.docker.io
		if strings.HasPrefix(name, "*.") {
			suffix := name[1:] // .docker.io
			if strings.HasSuffix(domain, suffix) && strings.Count(domain, ".") >= strings.Count(suffix, ".") {
				return true
			}
		}
	}
	return cert.Subject.CommonName == domain
}

// Test 对一个域名测速并返回结果。cands 为候选 IP 列表。
// timeout 3s:国际链路拥堵时 2s 易误判,放宽可提高成功率。
func Test(domain string, cands []string) (Result, error) {
	type scored struct {
		ip   string
		lat  int
	}
	results := make([]scored, len(cands))
	errs := make([]error, len(cands))

	var wg sync.WaitGroup
	for i, ip := range cands {
		wg.Add(1)
		go func(i int, ip string) {
			defer wg.Done()
			lat, err := tcpLatency(ip, "443", 3*time.Second, 3)
			if err != nil {
				errs[i] = err
				return
			}
			results[i] = scored{ip: ip, lat: lat}
		}(i, ip)
	}
	wg.Wait()

	ok := make([]scored, 0, len(cands))
	for i, r := range results {
		if errs[i] == nil {
			ok = append(ok, r)
		}
	}
	if len(ok) == 0 {
		return Result{}, fmt.Errorf("speedtest %s: all %d candidates failed", domain, len(cands))
	}
	sort.Slice(ok, func(a, b int) bool { return ok[a].lat < ok[b].lat })

	// 逐候选验证(按延迟序,前 5 个):第一个通过 TLS+HTTP 校验的入选。
	// 不用"纯 TCP 排序回退"——测速时通、使用时不达的 IP(如部分网络对
	// Fastly/GitHub IP 的不稳定路由)会被写入导致站点打不开;全部验证
	// 失败则保守放弃该域名。
	top := ok
	if len(top) > 5 {
		top = top[:5]
	}
	for _, s := range top {
		if tlsOK(domain, s.ip) {
			r := Result{Domain: domain, BestIP: s.ip, Latency: s.lat}
			// 备用:下一位通过验证的候选
			for _, s2 := range top {
				if s2.ip != s.ip && tlsOK(domain, s2.ip) {
					r.BackupIP = s2.ip
					break
				}
			}
			return r, nil
		}
	}
	return Result{}, fmt.Errorf("speedtest %s: no candidate passed TLS/HTTP verification", domain)
}
