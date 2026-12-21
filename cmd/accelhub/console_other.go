//go:build !windows

package main

// attachParentConsole 非 Windows 平台无需处理(CLI 始终连接终端)。
func attachParentConsole() {}
