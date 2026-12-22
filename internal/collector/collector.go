// Package collector 从多个来源并发采集候选 IP:
// 系统 DNS、国内可达 DoH(AliDNS / DNSPod)与海外 DoH(Cloudflare / Google),
// 并始终并入内置的可信种子 IP(用于对抗 DNS 污染,尤其是 Docker Hub 域名)。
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
	Source string // system-dns | doh-223.5.5.5 | seed | ...
}

// dohProvider DoH 查询通道。全部走标准 JSON API(GET /resolve 或 /dns-query)。
// group 标识 DNS 服务商:同一服务商的多个入口只算一个"已应答来源",
// 早返回要求至少 2 个不同服务商应答且其中包含 DNSPod(国内对 GitHub
// 等域名解析准确度最高的通道),避免 AliDNS 的污染结果抢先触发早返回。
type dohProvider struct {
	name  string
	group string
	url   string
}

var dohProviders = []dohProvider{
	{"doh-223.5.5.5", "alidns", "https://223.5.5.5/resolve"},
	{"doh-223.6.6.6", "alidns", "https://223.6.6.6/resolve"},
	{"doh-1.12.12.12", "dnspod", "https://1.12.12.12/dns-query"},
	{"doh-120.53.53.53", "dnspod", "https://120.53.53.53/dns-query"},
	{"doh-doh.pub", "dnspod", "https://doh.pub/dns-query"},
	{"doh-1.1.1.1", "cloudflare", "https://1.1.1.1/dns-query"},
	{"doh-8.8.8.8", "google", "https://8.8.8.8/resolve"},
}

// 采集预算与早返回宽限(变量便于测试注入)。
var (
	collectBudget = 2500 * time.Millisecond // 单域名采集总预算
	collectGrace  = 300 * time.Millisecond  // 已有可信来源应答后的等待宽限
)

// builtinSeeds 内置可信种子 IP:按域名给出已知的官方/云厂商地址段代表 IP。
//
// 为什么需要:国内递归 DNS 对 Docker Hub 域名普遍返回污染结果(Facebook /
// Dropbox 等无关 IP),DoH 走国内递归同样被污染,仅靠 DNS 无法得到真实 IP。
// 种子只作为候选,最终是否可用完全由测速阶段的 TCP + TLS 证书校验决定,
// 因此过期或错误的种子不会被写入 hosts。
//
// 同时覆盖 GitHub 域名:当 DNS 被污染或解析异常时仍能拿到可用候选。
var builtinSeeds = map[string][]string{
	// ---- GitHub ----
	"github.com": {
		"20.205.243.166", "20.6.7.17", "20.247.166.64",
		"140.82.112.3", "140.82.113.3", "140.82.114.3", "140.82.116.3", "140.82.112.4",
	},
	"api.github.com": {
		"20.205.243.168", "140.82.112.6", "140.82.113.6", "140.82.114.6", "140.82.116.6",
		"172.182.252.137",
	},
	"raw.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"objects.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"codeload.github.com": {
		"20.247.166.65", "20.6.7.16", "20.205.243.165", "20.29.134.24",
		"140.82.112.10", "140.82.113.10", "140.82.114.10",
	},
	"github.githubassets.com": {
		"185.199.108.215", "185.199.109.215", "185.199.110.215", "185.199.111.215",
	},
	"central.github.com": {
		"140.82.112.22", "140.82.113.22", "140.82.114.21", "140.82.114.22",
	},
	"gist.github.com": {
		"20.205.243.166", "20.247.166.64", "20.6.7.17", "20.169.109.160",
		"140.82.113.3", "140.82.114.3", "140.82.114.4",
	},
	"avatars.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"camo.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"user-images.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"private-user-images.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"media.githubusercontent.com": {
		"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133",
	},
	"release-assets.githubusercontent.com": {
		"185.199.108.154", "185.199.109.154", "185.199.110.154", "185.199.111.154",
	},

	// ---- Docker Hub ----
	// 2026-12-22 经 Google Public DNS 多次采样核实,按域名分别维护,不可混用:
	//   registry-1.docker.io             AWS us-east-1 ELB 轮转池(多次采样并集)
	//   auth.docker.io                   Cloudflare 边缘(104.18.43.178 / 172.64.144.78)
	//   production.cloudflare.docker.com Cloudflare CDN(104.16.97-101.215)
	//   docker.io                        AWS ELB(3 个地址)
	//   hub.docker.com                   Cloudflare 边缘(104.18.43.187 / 172.64.144.69)
	// 注意:这些域名的 SNI 在国内网络可能被阻断(TCP 建连后 TLS 握手被重置),
	// 此时任何种子 IP 都无法通过 TLS 校验,属于线路限制而非种子错误。
	"registry-1.docker.io": {
		"3.216.164.230", "18.213.75.225", "100.31.168.214", "98.87.125.143",
		"34.199.149.176", "52.86.155.222", "44.207.191.176", "52.86.93.229",
		"32.201.170.13", "44.193.188.88", "18.210.83.59", "52.2.178.146",
		"107.20.224.235", "35.168.149.31", "52.21.188.186", "98.83.70.68",
		"54.165.248.33", "54.163.9.144", "54.84.221.172", "184.195.94.126",
		"98.82.39.226", "100.56.124.203", "32.196.12.193",
	},
	// auth.docker.io: Cloudflare 边缘。
	"auth.docker.io": {
		"104.18.43.178", "172.64.144.78",
	},
	// production.cloudflare.docker.com: Cloudflare CDN(blob 下载)。
	"production.cloudflare.docker.com": {
		"104.16.97.215", "104.16.98.215", "104.16.99.215",
		"104.16.100.215", "104.16.101.215",
	},
	// docker.io: 短域名入口(AWS ELB,返回 301 到 hub.docker.com)。
	"docker.io": {
		"54.146.190.197", "98.80.22.4", "35.170.132.127",
	},
	// hub.docker.com: Cloudflare 边缘。
	"hub.docker.com": {
		"104.18.43.187", "172.64.144.69",
	},
}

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

// Collect 并发采集一个域名的候选 IP 列表(系统 DNS + DoH + 内置种子)。
func Collect(domain string) ([]Candidate, error) {
	return CollectContext(context.Background(), domain)
}

// CollectContext 并发采集一个域名的候选 IP 列表,可用 ctx 取消。
//
// 候选来源:系统 DNS、多个 DoH、内置种子。内置种子始终加入,确保即使
// DNS 全部被污染(Docker Hub 在国内的典型情况)仍有真实候选可测。
//
// 早返回:至少 2 个不同服务商应答且其中包含 DNSPod 时,只再等待
// collectGrace 就返回并取消其余慢查询,避免 1.1.1.1 / 8.8.8.8 等不可达
// 通道把每个域名拖到超时。
func CollectContext(parent context.Context, domain string) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(parent, collectBudget)
	defer cancel()

	var mu sync.Mutex
	seen := make(map[string]bool)
	results := make([]Candidate, 0, 16)
	answeredGroups := make(map[string]bool)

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

	// 内置种子:不依赖 DNS,始终参与候选。
	for _, ip := range builtinSeeds[domain] {
		add(ip, "seed")
	}

	// 早返回信号:至少 2 个不同服务商应答且包含 DNSPod。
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
	markAnswered := func(group string) {
		mu.Lock()
		answeredGroups[group] = true
		n := len(answeredGroups)
		trusted := answeredGroups["dnspod"]
		mu.Unlock()
		if n >= 2 && trusted {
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
			if addIPs(ips, p.name) {
				markAnswered(p.group)
			}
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
