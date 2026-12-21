//go:build windows

package main

import (
	"fmt"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

// 桌面窗口基准尺寸(96 DPI 下的逻辑像素),运行时按窗口 DPI 等比缩放。
// 最小尺寸固定:1120x720 可完整容纳总览双栏卡片与双栏域名清单。
const (
	desktopMinWidth   = 1120
	desktopMinHeight  = 720
	desktopInitWidth  = 1200
	desktopInitHeight = 800
)

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procGetDpiForWindow       = user32.NewProc("GetDpiForWindow")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procShowWindow            = user32.NewProc("ShowWindow")
	procGetConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
)

// runDesktopWindow 以 WebView2 原生窗口展示管理界面(单文件体验)。
// HTTP 服务已由调用方 goroutine 启动;窗口关闭即退出。
// 需要 WebView2 Runtime(Windows 10/11 通常已随 Edge 预装)。
func runDesktopWindow(addr string) error {
	// 兼容控制台子系统构建:释放(独占时隐藏)控制台,避免弹出终端窗口。
	// 使用 -ldflags "-H=windowsgui" 构建时无控制台,此处为空操作。
	detachConsoleWindow()

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		WindowOptions: webview2.WindowOptions{
			Title:  "AccelHub — GitHub & Docker Hub 加速",
			Width:  desktopInitWidth,
			Height: desktopInitHeight,
			Center: true,
		},
	})
	if w == nil {
		return fmt.Errorf("WebView2 初始化失败,请确认已安装 Microsoft Edge WebView2 Runtime")
	}
	defer w.Destroy()

	hwnd := uintptr(w.Window())
	scale := windowDPIScale(hwnd)
	minW, minH := int(float64(desktopMinWidth)*scale), int(float64(desktopMinHeight)*scale)
	initW, initH := int(float64(desktopInitWidth)*scale), int(float64(desktopInitHeight)*scale)

	// 初始尺寸不超过工作区;最小尺寸保持固定。
	_, _, workW, workH := primaryWorkArea()
	if workW > 0 && workH > 0 {
		if initW > workW {
			initW = workW
		}
		if initH > workH {
			initH = workH
		}
	}
	if initW < minW {
		initW = minW
	}
	if initH < minH {
		initH = minH
	}

	// HintNone:恢复可拖动缩放/最大化的窗口样式并设置初始尺寸;
	// HintMin:通过 WM_GETMINMAXINFO 固定最小拖动尺寸,不能缩到更小。
	w.SetSize(initW, initH, webview2.HintNone)
	w.SetSize(minW, minH, webview2.HintMin)
	centerWindow(hwnd, initW, initH)

	w.Navigate("http://" + addr)
	w.Run() // 阻塞直至窗口关闭
	return nil
}

// detachConsoleWindow 断开控制台。仅当控制台由本进程独占(双击启动)时隐藏其窗口;
// 从已有终端启动时只分离,不影响用户原来的终端窗口。
func detachConsoleWindow() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	var pids [4]uint32
	n, _, _ := procGetConsoleProcessList.Call(
		uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)),
	)
	if n == 1 {
		procShowWindow.Call(hwnd, 0) // SW_HIDE
	}
	procFreeConsole.Call()
}

// windowDPIScale 返回窗口 DPI 相对 96 的缩放比例。
func windowDPIScale(hwnd uintptr) float64 {
	if procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi > 0 {
			return float64(dpi) / 96.0
		}
	}
	return 1
}

// primaryWorkArea 返回主屏工作区(不含任务栏)的左上角与宽高。
func primaryWorkArea() (left, top, width, height int) {
	var r struct {
		Left, Top, Right, Bottom int32
	}
	ret, _, _ := procSystemParametersInfoW.Call(
		0x0030, // SPI_GETWORKAREA
		0,
		uintptr(unsafe.Pointer(&r)),
		0,
	)
	if ret == 0 {
		return 0, 0, 0, 0
	}
	return int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)
}

// centerWindow 把窗口移动到工作区中央(不改变尺寸与 Z 序)。
func centerWindow(hwnd uintptr, w, h int) {
	left, top, workW, workH := primaryWorkArea()
	if workW <= 0 || workH <= 0 {
		return
	}
	x := left + (workW-w)/2
	y := top + (workH-h)/2
	if x < left {
		x = left
	}
	if y < top {
		y = top
	}
	const swpNoSize, swpNoZOrder = 0x0001, 0x0004
	procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder)
}
