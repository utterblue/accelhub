//go:build !windows

package hosts

// flushDNSCache 非 Windows 平台:glibc 每次解析都会读取 /etc/hosts;
// 有 nscd 的环境可另行刷新,这里保持无外部依赖的空操作。
func flushDNSCache() {}
