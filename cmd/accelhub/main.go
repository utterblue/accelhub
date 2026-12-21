// Command accelhub 是 GitHub 与 Docker Hub 访问加速工具的入口。
//
// 加速原理:hosts 直连 —— 从系统 DNS 与多个 DoH 来源并发采集候选 IP,
// 实测 TCP/TLS 延迟选优后,把域名固定写入系统 hosts。
// 全程不终止、不解密 HTTPS。
//
// 用法:
//   accelhub                       # Windows:原生窗口内嵌 UI;Linux:Web 服务(127.0.0.1:8787)
//   accelhub -action enable        # CLI:测速并写入 hosts
//   accelhub -action disable       # CLI:还原 hosts
//   accelhub -action status        # CLI:查看当前状态
//   accelhub -action service -service-op install    # 安装开机自启服务
//   accelhub -action service -service-op uninstall  # 卸载服务
//   accelhub -elevated-worker <file>   # (内部)UAC 提权子进程:执行 hosts 操作
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"accelhub/internal/api"
	"accelhub/internal/collector"
	"accelhub/internal/config"
	"accelhub/internal/hosts"
	"accelhub/internal/speedtest"

	"github.com/kardianos/service"
)

func main() {
	var (
		configPath       string
		siteSel         string
		action          string
		hostsPath       string
		addr            string
		logFile         string
		serviceOp       string
		elevatedWorker  string
	)
	flag.StringVar(&configPath, "config", "assets/domains.yaml", "域名清单路径(缺失时自动使用内嵌副本)")
	flag.StringVar(&siteSel, "site", "all", "站点:github | dockerhub | all(CLI enable)")
	flag.StringVar(&action, "action", "web", "动作:web | enable | disable | status | service")
	flag.StringVar(&serviceOp, "service-op", "", "服务操作:install | uninstall")
	flag.StringVar(&elevatedWorker, "elevated-worker", "", "内部:提权子进程执行 hosts 操作后的 payload 文件")
	flag.StringVar(&hostsPath, "hosts", "", "hosts 文件路径(默认按系统自动选择)")
	flag.StringVar(&addr, "addr", "127.0.0.1:8787", "Web 界面监听地址(仅回环)")
	flag.StringVar(&logFile, "logfile", "", "日志文件路径(可选)")
	flag.Parse()

	// 未显式传 -addr 时,优先使用界面中保存过的管理端口
	addrExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "addr" {
			addrExplicit = true
		}
	})
	if !addrExplicit && (action == "" || action == "web" || action == "service") {
		if saved := config.LoadSavedAddr(config.DefaultSettingsPath()); saved != "" {
			addr = saved
		}
	}

	if hostsPath == "" {
		hostsPath = hosts.DefaultPath()
	}

	// 提权子进程模式:完成 hosts 操作后退出(由 api 层发起)
	if elevatedWorker != "" {
		if err := runElevatedWorker(elevatedWorker); err != nil {
			fmt.Fprintln(os.Stderr, "错误:", err)
			os.Exit(1)
		}
		return
	}

	// GUI 子系统构建下,CLI/服务安装等非桌面模式接回父终端以保留输出
	if action != "" && action != "web" {
		attachParentConsole()
	}

	if err := run(configPath, siteSel, action, serviceOp, hostsPath, addr, logFile); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(configPath, siteSel, action, serviceOp, hostsPath, addr, logFile string) error {
	switch action {
	case "service":
		return runServiceOp(serviceOp, configPath, hostsPath, addr, logFile)
	case "enable", "disable", "status":
		return runCLI(configPath, siteSel, action, hostsPath)
	default: // web / ""
		return runWeb(configPath, hostsPath, addr, logFile)
	}
}

// ---- Web / 桌面窗口模式 ----

func runWeb(configPath, hostsPath, addr, logFile string) error {
	// Windows 桌面模式:启动时一次性整体提权,运行期间不再反复弹 UAC
	if runtime.GOOS == "windows" && relaunchIfNotElevated() {
		return nil
	}

	srv, err := api.New(addr, configPath, hostsPath, logFile)
	if err != nil {
		return err
	}
	srv.SettingsFile = config.DefaultSettingsPath()

	// Windows:原生窗口内嵌 UI(WebView2);服务/无头环境回退为浏览器
	if runtime.GOOS == "windows" {
		go func() { _ = srv.Start() }()
		time.Sleep(600 * time.Millisecond) // 等服务就绪
		return runDesktopWindow(addr)
	}

	fmt.Printf("AccelHub Web 界面: http://%s\n", addr)
	return srv.Start()
}

// runElevatedWorker 提权子进程:读取 payload 文件,执行 hosts 操作,写回结果。
func runElevatedWorker(payloadFile string) error {
	data, err := os.ReadFile(payloadFile)
	if err != nil {
		return err
	}
	var p struct {
		Op     string            `json:"op"`
		Path   string            `json:"path"`
		Entries map[string]string `json:"entries"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}

	var opErr error
	switch p.Op {
	case "write":
		opErr = hosts.Write(p.Path, p.Entries)
	case "remove":
		opErr = hosts.Remove(p.Path)
	default:
		return fmt.Errorf("未知提权操作 %q", p.Op)
	}

	result := map[string]any{"result": "done"}
	if opErr != nil {
		result["error"] = opErr.Error()
	}
	out, _ := json.Marshal(result)
	return os.WriteFile(payloadFile, out, 0o644)
}

// ---- CLI 模式 ----

func runCLI(configPath, siteSel, action, hostsPath string) error {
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
	return actionEnable(hostsPath, sel)
}

// actionEnable 对选中站点的全部域名测速选优并写入 hosts。
// 注意:遍历 site.Domains 而非 EnabledDomains —— CLI 显式请求开启,
// 站点开关是运行时状态,配置中的 enabled 仅是初始默认值。
func actionEnable(hostsPath string, sites []config.Site) error {
	entries := map[string]string{}
	for _, site := range sites {
		for _, d := range site.Domains {
			cands, err := collector.Collect(d.Name)
			if err != nil {
				fmt.Printf("✗ %-38s 采集失败: %v\n", d.Name, err)
				continue
			}
			res, err := speedtest.Test(d.Name, candidateIPs(cands))
			if err != nil {
				// 网络抖动导致的偶发失败:重试一次
				fmt.Printf("✗ %-38s 测速失败: %v(重试)\n", d.Name, err)
				time.Sleep(500 * time.Millisecond)
				res, err = speedtest.Test(d.Name, candidateIPs(cands))
			}
			if err != nil {
				fmt.Printf("✗ %-38s 测速失败: %v\n", d.Name, err)
				continue
			}
			entries[d.Name] = res.BestIP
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
	fmt.Printf("%-38s %-16s %s\n", "域名", "当前 IP", "状态")
	for d, ip := range entries {
		fmt.Printf("%-38s %-16s %s\n", d, ip, "已加速")
	}
	_ = sites
	return nil
}

// ---- 服务模式(Windows 服务 / Linux systemd) ----

// serviceProgram 实现 service.Interface:服务启动时拉起 Web 界面。
type serviceProgram struct {
	configPath string
	hostsPath  string
	addr       string
	logFile    string
}

func (p *serviceProgram) Start(_ service.Service) error {
	srv, err := api.New(p.addr, p.configPath, p.hostsPath, p.logFile)
	if err != nil {
		return err
	}
	srv.SettingsFile = config.DefaultSettingsPath()
	go func() {
		_ = srv.Start() // 服务模式下 Web 界面绑定回环,供本机浏览器访问
	}()
	return nil
}

func (p *serviceProgram) Stop(_ service.Service) error {
	return nil // 进程由 SCM/systemd 终止;hosts 标记块保持最后状态
}

func runServiceOp(serviceOp, configPath, hostsPath, addr, logFile string) error {
	prg := &serviceProgram{
		configPath: configPath,
		hostsPath:  hostsPath,
		addr:       addr,
		logFile:    logFile,
	}
	svcConfig := &service.Config{
		Name:        "AccelHub",
		DisplayName: "AccelHub — GitHub & Docker Hub 加速",
		Description: "hosts 直连加速 GitHub 与 Docker Hub(不解密 HTTPS),提供本机 Web 管理界面。",
		UserName:    "LocalSystem",
		Option:      map[string]interface{}{"StartType": "automatic"},
	}
	s, err := service.New(prg, svcConfig)
	if err != nil {
		return err
	}

	switch serviceOp {
	case "install":
		if err := s.Install(); err != nil {
			return fmt.Errorf("安装服务(需要管理员/root 权限): %w", err)
		}
		fmt.Println("服务已安装。启动服务:", svcConfig.Name)
		return s.Start()
	case "uninstall":
		_ = s.Stop()
		if err := s.Uninstall(); err != nil {
			return fmt.Errorf("卸载服务: %w", err)
		}
		fmt.Println("服务已卸载。")
		return nil
	case "":
		return s.Run()
	default:
		return fmt.Errorf("未知服务操作 %q(可选:install / uninstall)", serviceOp)
	}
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
