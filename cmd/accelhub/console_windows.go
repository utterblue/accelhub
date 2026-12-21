//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

var (
	procAttachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	procGetConsole    = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
)

// attachParentConsole 为 GUI 子系统构建的 CLI 模式接回父进程控制台,
// 使 -action enable/disable/status/service 等命令仍能在终端输出结果。
// 控制台子系统构建或由双击启动时为空操作/失败即返回。
func attachParentConsole() {
	if hwnd, _, _ := procGetConsole.Call(); hwnd != 0 {
		return // 已有控制台
	}
	const attachParentProcess = ^uintptr(0) // 0xFFFFFFFF
	if r, _, _ := procAttachConsole.Call(attachParentProcess); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
}
