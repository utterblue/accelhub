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
	"sort"

	"accelhub/internal/collector"
	"accelhub/internal/config"
	"accelhub/internal/hosts"
	"accelhub/internal/speedtest"
)

func main() {
	var (
		configPath string
		siteSel    string
		action     string
		hostsPath  string
	)
	flag.StringVar(&configPath, "config", "config/domains.yaml", "域名清单路径")
	flag.StringVar(&siteSel, "site", "all", "站点:github | dockerhub | all")
	flag.StringVar(&action, "action", "enable", "动作:enable | disable | status")
	flag.StringVar(&hostsPath, "hosts", "", "hosts 文件路径(默认按系统自动选择;测试时可指定)")
	flag.Parse()

	if hostsPath == "" {
		hostsPath = hosts.DefaultPath()
	}

	if err := run(configPath, siteSel, action, hostsPath); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(configPath, siteSel, action, hostsPath string) error {
	// disable / status 不依赖域名清单,避免不必要的配置加载
	if action == "disable" {
		return actionDisable(hostsPath)
	}
	if action == "status" {
		return actionStatus(hostsPath, nil)
	}

	sites, err := config.Load(configPath)
	if err != nil {
		return err
	}

	sel := sites
	if siteSel != "all" {
		found := false
		for _, s := range sites {
			if s.Name == siteSel {
				sel = []config.Site{s}
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("未知站点 %q(可选:github / dockerhub / all)", siteSel)
		}
	}

	switch action {
	case "enable", "":
		return actionEnable(hostsPath, sel)
	default:
		return fmt.Errorf("未知动作 %q(可选:enable / disable / status)", action)
	}
}

// actionEnable 对选中站点的全部域名测速选优并写入 hosts。
func actionEnable(hostsPath string, sites []config.Site) error {
	entries := map[string]string{}
	var report []speedtest.Result

	for _, site := range sites {
		for _, d := range config.EnabledDomains(site) {
			cands, err := collector.Collect(d.Name)
			if err != nil {
				fmt.Printf("✗ %-38s 采集失败: %v\n", d.Name, err)
				continue
			}
			res, err := speedtest.Test(d.Name, candidateIPs(cands))
			if err != nil {
				fmt.Printf("✗ %-38s 测速失败: %v\n", d.Name, err)
				continue
			}
			entries[d.Name] = res.BestIP
			report = append(report, res)
			fmt.Printf("✓ %-38s → %-15s %3d ms(备用 %s)\n",
				d.Name, res.BestIP, res.Latency, orDash(res.BackupIP))
		}
	}

	if len(entries) == 0 {
		return fmt.Errorf("没有任何域名测速成功,hosts 未修改")
	}
	if err := hosts.Write(hostsPath, entries); err != nil {
		return err
	}
	fmt.Printf("\n已写入 %s(%d 条,备份已生成)\n", hostsPath, len(entries))
	return nil
}

// actionDisable 移除标记块并还原备份。
func actionDisable(hostsPath string) error {
	if err := hosts.Remove(hostsPath); err != nil {
		return err
	}
	fmt.Printf("已还原 %s\n", hostsPath)
	return nil
}

// actionStatus 展示 hosts 标记块当前内容。
func actionStatus(hostsPath string, sites []config.Site) error {
	entries, err := hosts.ParseBlock(hostsPath)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Println("AccelHub 加速未开启(hosts 无标记块)")
		return nil
	}
	names := make([]string, 0, len(entries))
	for d := range entries {
		names = append(names, d)
	}
	sort.Strings(names)
	fmt.Printf("%-38s %-16s %s\n", "域名", "当前 IP", "状态")
	for _, d := range names {
		fmt.Printf("%-38s %-16s %s\n", d, entries[d], "已加速")
	}
	_ = sites
	return nil
}

func candidateIPs(cands []collector.Candidate) []string {
	ips := make([]string, len(cands))
	for i, c := range cands {
		ips[i] = c.IP
	}
	return ips
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
