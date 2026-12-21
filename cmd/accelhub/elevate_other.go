//go:build !windows

package main

// relaunchIfNotElevated 非 Windows 平台无需整体提权,直接正常启动。
func relaunchIfNotElevated() bool { return false }
