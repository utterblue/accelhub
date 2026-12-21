//go:build !windows

package api

import "accelhub/internal/hosts"

// isAdmin 非 Windows 平台:容器内以 root 运行或已 sudo,按可写处理。
func isAdmin() bool { return true }

// writeHostsElevated / removeHostsElevated:非 Windows 直接写(容器 root 挂载)。
func writeHostsElevated(path string, entries map[string]string) error {
	return hosts.Write(path, entries)
}

func removeHostsElevated(path string) error {
	return hosts.Remove(path)
}
