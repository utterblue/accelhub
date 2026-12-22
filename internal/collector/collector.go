// Package collector 从多个来源并发采集候选 IP:
// 系统 DNS、国内可达 DoH(AliDNS / DNSPod)与海外 DoH(Cloudflare / Google),
// 仅在完全没有解析结果时使用兜底固定段。
//
// 仅做 DNS 查询,去重并剔除私有/保留/回环/CGNAT 段;IPv6 候选默认不参与
// (国内 IPv6 出口常不可用,hosts 方案天然强制 IPv4)。
package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Candidate 一个候选 IP 及其来源。
type Candidate struct {
	IP     string
	Source string // system-dns | doh-223.5.5.5 | doh-1.12.12.12 | ... | fallback
}

// dohProvider DoH 查询通道。全部走标准 JSON API(GET /resolve 或 /dns-query)。
// 优先使用 IP 直连的国内 DoH(不依赖可能被污染的系统 DNS 做引导);
// 1.1.1.1 / 8.8.8.8 在部分网络不可达,靠采集预算与早返回机制避免拖慢整体。
var dohProviders = []dohProvider{
	{"doh-223.5.5.5", "https://223.5.5.5/resolve"},
	{"doh-1.12.12.12", "https://1.12.12.12/dns-query"},
	{"doh-223.6.6.6", "https://223.6.6.6/resolve"},
	{"doh-120.53.53.53", "https://120.53.53.53/dns-query"},
	{"doh-1.1.1.1", "https://1.1.1.1/dns-query"},
	{"doh-8.8.8.8", "https://8.8.8.8/resolve"},
}

type dohProvider struct {
	name string
	url  string
}

// 采集预算与早返回宽限(变量便于测试注入)。
var (
	collectBudget = 2500 * time.Millisecond // 单域名采集总预算
	collectGrace  = 300 * time.Millisecond  // 已有 2 个来源应答后的等待宽限
)

// fallbackIPs 兜底固定段内的代表 IP(Cloudflare anycast / Fastly)。
// 仅在 DNS/DoH 完全没有结果时加入,由 TLS 校验兜底过滤(错配 IP 不会入选)。
var fallbackIPs = []string{"104.16.0.1", "172.64.0.1", "151.101.1.1"}

// dohHTTPClient DoH 请求客户端:沿用系统代理配置(如有),单次请求受 ctx 预算约束。
var dohHTTPClient = &http.Client{}

// validPublicIPv4 判断是否为可参与测速的公网 IPv4:
// 排除回环/私有/链路本地/未指定/CGNAT(100.64.0.0/10)。
func validPublicIPv4(ip net.IP) bool {
	if ip == nil || ip.To4() == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return false
	}
	c := ip.To4()
	if c[0] == 100 && c[1] >= 64 && c[1] <= 127 { // CGNAT 100.64.0.0/10
		return false
	}
	return true
}

// Collect 并发采集一个域名的候选 IP 列表(系统 DNS + DoH + 兜底)。
func Collect(domain string) ([]Candidate, error) {
	return CollectContext(context.Background(), domain)
}

// CollectContext 并发采集一个域名的候选 IP 列表,可用 ctx 取消。
//
// 至少 2 个来源应答后只再等待 collectGrace 就提前返回并取消其余慢查询,
// 避免 1.1.1.1 / 8.8.8.8 等不可达通道把每个域名拖到超时。
func CollectContext(parent context.Context, domain string) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(parent, collectBudget)
	defer cancel()

	var mu sync.Mutex
	seen := make(map[string]bool)
	results := make([]Candidate, 0, 8)
	answered := 0

	// add 去重并过滤非法/IPv6/保留地址,返回是否新增成功。
	add := func(ip, source string) bool {
		if ip == "" {
			return false
		}
		parsed := net.ParseIP(ip)
		if parsed == nil || !validPublicIPv4(parsed) {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if seen[ip] {
			return false
		}
		seen[ip] = true
		results = append(results, Candidate{IP: ip, Source: source})
		return true
	}

	// 至少 2 个 DoH 来源给出有效结果后通知主循环进入宽限倒计时
	// (系统 DNS 可能被污染,不单独计入触发条件;同一来源返回的 IP 与其它
	// 来源重复时仍算"已应答",避免等满预算)。
	answeredCh := make(chan struct{}, 1)
	addIPs := func(ips []string, source string) bool {
		valid := false
		for _, ip := range ips {
			if parsed := net.ParseIP(ip); parsed != nil && validPublicIPv4(parsed) {
				valid = true
				add(ip, source)
			}
		}
		return valid
	}
	addSource := func(ips []string, source string) {
		if !addIPs(ips, source) {
			return
		}
		mu.Lock()
		answered++
		n := answered
		mu.Unlock()
		if n == 2 {
			select {
			case answeredCh <- struct{}{}:
			default:
			}
		}
	}

	var wg sync.WaitGroup

	// 系统 DNS(基线;可能被污染,交由后续 TLS 校验过滤,不计入早返回条件)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ips, err := net.DefaultResolver.LookupHost(ctx, domain)
		if err != nil || len(ips) == 0 {
			return
		}
		addIPs(ips, "system-dns")
	}()

	// DoH 通道
	for _, p := range dohProviders {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			ips, err := dohQuery(ctx, domain, p.url)
			if err != nil || len(ips) == 0 {
				return
			}
			addSource(ips, p.name)
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	budget := time.NewTimer(collectBudget)
	defer budget.Stop()
	var graceC <-chan time.Time
	graceTimer := time.NewTimer(time.Hour)
	defer graceTimer.Stop()

wait:
	for {
		select {
		case <-done:
			break wait
		case <-budget.C:
			break wait
		case <-answeredCh:
			graceTimer.Reset(collectGrace)
			graceC = graceTimer.C
		case <-graceC:
			break wait
		}
	}

	cancel()
	<-done // 等待仍在途的查询随 ctx 取消退出,避免后台 goroutine 泄漏

	mu.Lock()
	out := append([]Candidate(nil), results...)
	mu.Unlock()

	if len(out) == 0 {
		// 完全没有解析结果时才启用固定段兜底(由 TLS 校验保证不会误用)。
		for _, ip := range fallbackIPs {
			add(ip, "fallback")
		}
		mu.Lock()
		out = append([]Candidate(nil), results...)
		mu.Unlock()
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("collect %s: no valid candidates", domain)
	}
	return out, nil
}

// dohResponse DoH JSON API 响应(仅取所需字段)。
type dohResponse struct {
	Status int `json:"Status"`
	Answer []struct {
		Name string `json:"name"`
		Type int    `json:"type"`
		Data string `json:"data"`
	} `json:"Answer"`
}

// dohQuery 通过 DoH JSON API 查询 A 记录,返回 IPv4 列表。
// 遇到 CNAME 且当前应答无 A 记录时,最多跟进 2 层目标域名。
func dohQuery(ctx context.Context, domain, endpoint string) ([]string, error) {
	return dohQueryDepth(ctx, domain, endpoint, 0)
}

func dohQueryDepth(ctx context.Context, domain, endpoint string, depth int) ([]string, error) {
	u := endpoint + "?name=" + url.QueryEscape(domain) + "&type=A"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")

	res, err := dohHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("doh %s: status %d", endpoint, res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var out dohResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.Status != 0 { // 0=NOERROR;2/3/5 等均视为失败
		return nil, fmt.Errorf("doh %s: rcode %d", endpoint, out.Status)
	}

	ips := make([]string, 0, 4)
	var cnames []string
	for _, a := range out.Answer {
		data := strings.TrimSpace(a.Data)
		if data == "" {
			continue
		}
		switch {
		case a.Type == 1:
			if ip := net.ParseIP(data); ip != nil && ip.To4() != nil {
				ips = append(ips, data)
			}
		case a.Type == 5:
			cnames = append(cnames, strings.TrimSuffix(data, "."))
		default:
			// 部分 DoH 不返回 type 字段:仅当数据本身能解析为 IPv4 时接受
			if a.Type == 0 {
				if ip := net.ParseIP(data); ip != nil && ip.To4() != nil {
					ips = append(ips, data)
				}
			}
		}
	}
	if len(ips) == 0 && len(cnames) > 0 && depth < 2 && ctx.Err() == nil {
		return dohQueryDepth(ctx, cnames[0], endpoint, depth+1)
	}
	return ips, nil
}
