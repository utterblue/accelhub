//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecute = shell32.NewProc("ShellExecuteW")
	user32MsgBox     = windows.NewLazySystemDLL("user32.dll")
	procMessageBoxW  = user32MsgBox.NewProc("MessageBoxW")
)

// relaunchIfNotElevated 在桌面模式启动时检查管理员权限:
//   - 已提权:返回 false,继续正常启动;
//   - 未提权:以 runas 重新启动自身(仅此一次 UAC),返回 true 让原进程退出。
//
// 这样运行过程中的开关/刷新 hosts 均直接写入,不再反复弹 UAC。
func relaunchIfNotElevated() bool {
	if windows.GetCurrentProcessToken().IsElevated() {
		return false
	}
	if err := relaunchElevated(); err != nil {
		showMessageBox("AccelHub 需要管理员权限",
			"AccelHub 通过修改系统 hosts 实现加速,需要管理员权限。\n"+
				"请在 UAC 提示中点击“是”后重新启动。\n\n"+err.Error())
	}
	return true
}

// relaunchElevated 以管理员身份重新启动当前可执行文件(保留原参数与工作目录)。
func relaunchElevated() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位程序路径失败: %w", err)
	}
	args := make([]string, 0, len(os.Args)-1)
	for _, a := range os.Args[1:] {
		args = append(args, windows.EscapeArg(a))
	}
	cmdLine := strings.Join(args, " ")
	cwd, _ := os.Getwd()

	verb, _ := syscall.UTF16PtrFromString("runas")
	exePtr, _ := syscall.UTF16PtrFromString(exe)
	argsPtr, _ := syscall.UTF16PtrFromString(cmdLine)
	cwdPtr, _ := syscall.UTF16PtrFromString(cwd)
	const swShowNormal = 1
	ret, _, _ := procShellExecute.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(argsPtr)),
		uintptr(unsafe.Pointer(cwdPtr)),
		swShowNormal,
	)
	if ret <= 32 {
		return fmt.Errorf("UAC 提权被取消或失败(代码 %d)", ret)
	}
	return nil
}

// showMessageBox 在无控制台的 GUI 构建中显示错误提示框。
func showMessageBox(title, text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	const mbOK, mbIconError = 0x00000000, 0x00000010
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), mbOK|mbIconError)
}
