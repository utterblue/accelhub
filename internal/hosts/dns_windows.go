//go:build windows

package hosts

import "golang.org/x/sys/windows"

var procDnsFlushResolverCache = windows.NewLazySystemDLL("dnsapi.dll").NewProc("DnsFlushResolverCache")

// flushDNSCache 清空 Windows DNS 客户端解析缓存,避免 hosts 写入后
// 已访问过的域名仍命中旧(可能被污染的)解析结果,表现为"开启加速无作用"。
func flushDNSCache() {
	if procDnsFlushResolverCache.Find() == nil {
		procDnsFlushResolverCache.Call()
	}
}
