// Package speedtest 并发测速引擎。
//
// 流程:候选 IP → TCP 443 握手测延迟(超时 3s,每 IP 测 3 次取中位数)
// → Top5 并发做 TLS 握手 + HTTP 验证 → 每域名选 Top1 为 BestIP、次优为备用。
// 测速只建立连接、不上传任何业务数据,安全无副作用。
package speedtest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxVerifyCandidates 单域名最多并发做 TLS/HTTP 校验的候选数。
// 国内 DNS 污染可能一次返回十几个假 IP(且 TCP 延迟很低),只校验前 5 个
// 会把排在后面的真实 IP(尤其是内置种子)挤掉;并发校验不增加整体耗时,
// 因此放宽到 32,覆盖所有来源去重后的候选。
const maxVerifyCandidates = 32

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

// certCoversDomain 判断证书 SAN/CN 是否覆盖目标域名:
// 精确匹配,或通配符证书只覆盖同级的单个标签(*.docker.io 覆盖 auth.docker.io,
// 但不覆盖 a.b.docker.io —— 严格按 RFC 6125 的单层通配规则)。
func certCoversDomain(cert *x509.Certificate, domain string) bool {
	if cert == nil {
		return false
	}
	for _, name := range cert.DNSNames {
		if name == domain {
			return true
		}
		if strings.HasPrefix(name, "*.") {
			suffix := name[1:] // ".docker.io"
			if strings.HasSuffix(domain, suffix) &&
				strings.Count(domain, ".") == strings.Count(suffix, ".") {
				return true
			}
		}
	}
	return cert.Subject.CommonName == domain
}

// tlsOK 验证 IP 确实承载该域名的 TLS 服务。
func tlsOK(domain, ip string) bool {
	return tlsOKContext(context.Background(), domain, ip)
}

// CheckIPContext 校验指定 IP 当前是否仍承载该域名的可用 TLS/HTTP 服务。
// 供后台巡检与故障切换复用:与测速使用同一套严格校验(直连 + 证书匹配 + 非 5xx)。
func CheckIPContext(ctx context.Context, domain, ip string) bool {
	return tlsOKContext(ctx, domain, ip)
}

// tlsOKContext 强制直连 ip:443(不走系统代理),以 domain 作为 SNI 完成证书校验,
// 并发送 HEAD 请求确认 HTTP 状态非 5xx(排除"证书对但服务挂"的节点)。
func tlsOKContext(ctx context.Context, domain, ip string) bool {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		Proxy: nil, // hosts 直连测速必须直连目标 IP,不经过系统代理
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip, "443"))
		},
		TLSClientConfig:   &tls.Config{ServerName: domain},
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
		// 不跟随跳转:HEAD 只校验"该 IP 上的本域名服务"是否可用,
		// 跟随 301/302 会把请求发往其他域名(如 docker.io → hub.docker.com),
		// 复用同一 IP 必然证书/主机不匹配而误判失败。
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://"+domain+"/", nil)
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
	if res.TLS == nil || len(res.TLS.PeerCertificates) == 0 {
		return false
	}
	return certCoversDomain(res.TLS.PeerCertificates[0], domain)
}

// Test 对一个域名测速并返回结果。cands 为候选 IP 列表。
func Test(domain string, cands []string) (Result, error) {
	return TestContext(context.Background(), domain, cands)
}

// TestContext 对一个域名测速并返回结果,可用 ctx 取消。
//
// 1. 所有候选 IP 并发 TCP 443 握手测延迟;
// 2. 按延迟排序后取前 5 个并发做 TLS/HTTP 校验(不再串行累加超时);
// 3. 选延迟最低且通过校验者为 BestIP,其次为 BackupIP。
func TestContext(ctx context.Context, domain string, cands []string) (Result, error) {
	if len(cands) == 0 {
		return Result{}, fmt.Errorf("speedtest %s: no candidates", domain)
	}
	type scored struct {
		ip  string
		lat int
	}
	latencies := make([]int, len(cands))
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
			latencies[i] = lat
		}(i, ip)
	}
	wg.Wait()

	ok := make([]scored, 0, len(cands))
	for i, ip := range cands {
		if errs[i] == nil {
			ok = append(ok, scored{ip: ip, lat: latencies[i]})
		}
	}
	if len(ok) == 0 {
		return Result{}, fmt.Errorf("speedtest %s: all %d candidates failed", domain, len(cands))
	}
	sort.SliceStable(ok, func(a, b int) bool { return ok[a].lat < ok[b].lat })

	// 候选验证:按延迟序并发校验,取延迟最低且通过者。
	// 不用"纯 TCP 排序回退"——测速时通、使用时不达的 IP(如污染 IP 或不稳定路由)
	// 会被写入导致站点打不开;全部验证失败则保守放弃该域名。
	// 最多校验前 12 个:污染来源可能给出大量假 IP 且 TCP 延迟低,只验前 5 个
	// 会漏掉后面的真实 IP;并发校验不增加整体耗时。
	top := ok
	if len(top) > maxVerifyCandidates {
		top = top[:maxVerifyCandidates]
	}
	valid := make([]bool, len(top))
	var vwg sync.WaitGroup
	for i := range top {
		vwg.Add(1)
		go func(i int) {
			defer vwg.Done()
			valid[i] = tlsOKContext(ctx, domain, top[i].ip)
		}(i)
	}
	vwg.Wait()

	for i, s := range top {
		if !valid[i] {
			continue
		}
		r := Result{Domain: domain, BestIP: s.ip, Latency: s.lat}
		for j := range top {
			if j != i && valid[j] {
				r.BackupIP = top[j].ip
				break
			}
		}
		return r, nil
	}
	return Result{}, fmt.Errorf("speedtest %s: no candidate passed TLS/HTTP verification", domain)
}
