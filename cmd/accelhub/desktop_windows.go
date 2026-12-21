//go:build windows

package main

import "github.com/jchv/go-webview2"

// runDesktopWindow 以 WebView2 原生窗口展示管理界面(单文件体验)。
// HTTP 服务已由调用方 goroutine 启动;窗口关闭即退出。
// 需要 WebView2 Runtime(Windows 10/11 通常已随 Edge 预装)。
func runDesktopWindow(addr string) error {
	w := webview2.New(false)
	defer w.Destroy()

	w.SetTitle("AccelHub — GitHub & Docker Hub 加速")
	w.SetSize(1120, 760, webview2.HintFixed)
	w.Navigate("http://" + addr)
	w.Run() // 阻塞直至窗口关闭
	return nil
}
