// Package collector 从多个来源并发采集候选 IP:
// 系统 DNS、Cloudflare/Google/阿里 DoH,兜底固定优质段。
//
// 仅做 DNS 查询,去重并剔除私有/保留/回环段;IPv6 候选默认不参与。
package collector

// Candidate 一个候选 IP 及其来源。
type Candidate struct {
	IP     string
	Source string // system-dns | doh-1.1.1.1 | doh-8.8.8.8 | doh-223.5.5.5 | fallback
}

// Collect 并发采集一个域名的候选 IP 列表。
func Collect(domain string) ([]Candidate, error) {
	// TODO(M1): 实现系统 DNS + DoH 并发查询与去重。
	return nil, nil
}
