//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

// runDesktopWindow 非 Windows 平台:打开浏览器访问 Web 界面,程序驻留。
func runDesktopWindow(addr string) error {
	fmt.Printf("AccelHub Web 界面: http://%s\n", addr)
	openBrowser(addr)
	select {} // 阻塞至进程终止
}

// openBrowser 打开本机浏览器。
func openBrowser(addr string) {
	url := "http://" + addr
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
	} else {
		_ = exec.Command("xdg-open", url).Start()
	}
}
