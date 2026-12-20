// Package speedtest 并发测速引擎。
//
// 流程:候选 IP → TCP 443 握手测延迟(超时 2s,测 3 次取中位数)
// → Top5 做 TLS 握手 + HTTP 验证 → 每域名选 Top1 写入 hosts。
// 测速只建立连接、不上传任何业务数据。
package speedtest

// Result 单域名测速结果。
type Result struct {
	Domain   string
	BestIP   string
	BackupIP string
	Latency  int // 毫秒
}

// Test 对一个域名测速并返回排序结果。
func Test(domain string, cands []string) ([]Result, error) {
	// TODO(M1): 实现并发 TCP/TLS 测速与排序。
	return nil, nil
}
