// Package collector 从多个来源并发采集候选 IP:
// 系统 DNS、Cloudflare/Google/阿里 DoH,兜底固定优质段。
//
// 仅做 DNS 查询,去重并剔除私有/保留/回环/CGNAT 段;IPv6 候选默认不参与
// (国内 IPv6 出口常不可用,hosts 方案天然强制 IPv4)。
package collector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Candidate 一个候选 IP 及其来源。
type Candidate struct {
	IP     string
	Source string // system-dns | doh-1.1.1.1 | doh-8.8.8.8 | doh-223.5.5.5 | fallback
}

// dohProviders DoH 查询通道。cloudflare 为 POST /dns-query 风格,
// 其余为 GET /resolve?name=...&type=A JSON 风格。
var dohProviders = []struct {
	name string
	url  string
}{
	{"doh-1.1.1.1", "https://1.1.1.1/dns-query"},
	{"doh-8.8.8.8", "https://8.8.8.8/resolve"},
	{"doh-223.5.5.5", "https://223.5.5.5/resolve"},
}

// fallbackIPs 兜底固定段内的代表 IP(Cloudflare anycast / Fastly)。
var fallbackIPs = []string{"104.16.0.1", "172.64.0.1", "151.101.1.1"}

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
	var mu sync.Mutex
	seen := make(map[string]bool)
	results := make([]Candidate, 0, 8)

	add := func(ip, source string) {
		if ip == "" {
			return
		}
		parsed := net.ParseIP(ip)
		if parsed == nil || !validPublicIPv4(parsed) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if seen[ip] {
			return
		}
		seen[ip] = true
		results = append(results, Candidate{IP: ip, Source: source})
	}

	var wg sync.WaitGroup
	wg.Add(len(dohProviders) + 2)

	// 系统 DNS
	go func() {
		defer wg.Done()
		ips, err := net.LookupHost(domain)
		if err != nil {
			return
		}
		for _, ip := range ips {
			add(ip, "system-dns")
		}
	}()

	// DoH 通道
	for _, p := range dohProviders {
		p := p
		go func() {
			defer wg.Done()
			ips, err := dohQuery(domain, p.url)
			if err != nil {
				return
			}
			for _, ip := range ips {
				add(ip, p.name)
			}
		}()
	}

	// 兜底固定段
	go func() {
		defer wg.Done()
		for _, ip := range fallbackIPs {
			add(ip, "fallback")
		}
	}()

	wg.Wait()
	if len(results) == 0 {
		return nil, fmt.Errorf("collect %s: no valid candidates", domain)
	}
	return results, nil
}

// dohQuery 通过 DoH 查询 A 记录,返回 IP 列表。
func dohQuery(domain, url string) ([]string, error) {
	client := &http.Client{Timeout: 4 * time.Second}

	if strings.Contains(url, "/dns-query") { // Cloudflare DoH
		body, _ := json.Marshal(map[string]string{"type": "A", "name": domain})
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/dns-json")
		req.Header.Set("Content-Type", "application/dns-json")
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		var out struct {
			Answer []struct{ Data string } `json:"Answer"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			return nil, err
		}
		ips := make([]string, 0, len(out.Answer))
		for _, a := range out.Answer {
			ips = append(ips, a.Data)
		}
		return ips, nil
	}

	// Google / 阿里 DoH(GET /resolve)
	res, err := client.Get(url + "?name=" + domain + "&type=A")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Answer []struct{ Data string } `json:"Answer"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	ips := make([]string, 0, len(out.Answer))
	for _, a := range out.Answer {
		ips = append(ips, a.Data)
	}
	return ips, nil
}
