// Command accelhub 是 GitHub 与 Docker Hub 访问加速工具的入口。
//
// 加速原理:hosts 直连 —— 从系统 DNS 与多个 DoH 来源并发采集候选 IP,
// 实测 TCP/TLS 延迟选优后,把域名固定写入系统 hosts。
// 全程不终止、不解密 HTTPS。
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	var (
		configPath = flag.String("config", "config/domains.yaml", "域名清单路径")
		webUI      = flag.Bool("web", true, "启动 Web 管理界面(127.0.0.1:8787)")
		headless   = flag.Bool("headless", false, "无头模式:仅 Web 界面,不做自启交互")
	)
	flag.Parse()

	fmt.Fprintln(os.Stdout, "AccelHub v0.1.0 — GitHub & Docker Hub 加速")
	fmt.Fprintln(os.Stdout, "加速模式:hosts 直连(不解密 HTTPS)")
	_ = configPath
	_ = webUI
	_ = headless

	// TODO(M1): 加载域名清单 → IP 采集 → 并发测速 → hosts 写入。
	// TODO(M2): 启动 internal/api Web 服务并 go:embed ui/。
}
