// Package api 提供 Web 管理界面的 HTTP 服务,仅绑定 127.0.0.1。
//
// 路由:
//
//	GET  /              内嵌 UI(go:embed)
//	GET  /api/state     站点/域名/当前 IP/延迟/模式
//	POST /api/toggle    开关某站点 {site, enabled}
//	POST /api/refresh   重测某站点 {site}
//	GET  /api/logs      最近日志
//
// 远程访问需经 fnOS 安全入口转发并启用 Token(M5 完善)。
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"accelhub/internal/collector"
	"accelhub/internal/config"
	"accelhub/internal/hosts"
	"accelhub/internal/log"
	"accelhub/internal/speedtest"
	"accelhub/ui"
)

// domainStatus 单个域名的展示状态。
type domainStatus struct {
	Name     string `json:"name"`
	Purpose  string `json:"purpose"`
	IP       string `json:"ip"`      // hosts 文件中真实生效的 IP(真值)
	TestIP   string `json:"testIp"`  // 最近一次测速选出的 IP(实时,hosts 尚未写入时也可见)
	Latency  int    `json:"latency"` // 毫秒
	Backup   string `json:"backup"`  // 备用 IP
	InHosts  bool   `json:"inHosts"` // 加速是否真实生效(hosts 中存在该条目)
	Testing  bool   `json:"testing"`
	Error    string `json:"error,omitempty"`    // 最近一次测速失败原因(成功/关闭后清空)
	LastTest string `json:"lastTest,omitempty"` // 该域名最近一次测速成功时间(RFC3339)
}

// siteStatus 站点级状态。
type siteStatus struct {
	Name     string         `json:"name"`
	Enabled  bool           `json:"enabled"`
	Mode     string         `json:"mode"` // hosts | off
	Domains  []domainStatus `json:"domains"`
	AvgMS    int            `json:"avgMs"`    // 平均延迟
	LastTest string         `json:"lastTest"` // RFC3339
	Testing  bool           `json:"testing"`  // 正在测速中
	Error    string         `json:"error,omitempty"`
}

// Version 当前版本号(构建时经 -ldflags "-X accelhub/internal/api.Version=..." 注入;
// 默认值供本地开发构建)。
var Version = "dev"

// 后台健康巡检参数(变量便于测试注入)。
var (
	healthInterval  = 60 * time.Second // 巡检周期
	healthFailLimit = 2                // 连续失败多少次触发自动重新测速
	healthCooldown  = 5 * time.Minute  // 同一站点两次自动重测的最小间隔
	healthCheckIP   = speedtest.CheckIPContext
)

// Server 管理界面服务。
type Server struct {
	Addr      string
	hostsPath string
	sites     []config.Site
	log       *log.Logger

	// SettingsFile 管理界面端口设置持久化文件路径(为空则不持久化)。
	SettingsFile string

	mu         sync.Mutex
	entries    map[string]string           // 域名 -> 当前 IP(全部站点最近成功结果)
	results    map[string]speedtest.Result // 域名 -> 最近测速结果
	lastAt     map[string]time.Time        // 域名 -> 最近测速成功时间
	enabled    map[string]bool             // site -> enabled
	testing    map[string]bool             // site -> 正在测速
	domTesting map[string]bool             // domain -> 正在测速
	domErr     map[string]string           // domain -> 最近一次失败原因
	siteErr    map[string]string           // site -> 最近一次测速/写 hosts 错误摘要
	runs       map[string]int              // site -> 测速代次(取消/重启后旧任务不回写)
	cancels    map[string]context.CancelFunc

	// 后台健康巡检状态
	healthFails map[string]int       // domain -> 连续巡检失败次数
	healthRunAt map[string]time.Time // site -> 上次自动重新测速时间(冷却)
	healthLogAt map[string]time.Time // site -> 上次巡检日志时间(限频)

	// hostsMu 串行化 hosts 文件的读改写,避免并发测速互相覆盖条目。
	hostsMu sync.Mutex

	handler http.Handler
	httpMu  sync.Mutex
	httpLn  net.Listener
	httpSrv *http.Server

	// measure 单域名测速入口(默认 measureDomain,测试可注入替身)。
	measure func(context.Context, string) (string, speedtest.Result, error)
}

// New 创建服务。configPath 为域名清单路径。
func New(addr, configPath, hostsPath, logFile string) (*Server, error) {
	sites, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	lg, err := log.New(500, logFile)
	if err != nil {
		return nil, err
	}
	s := &Server{
		Addr:        addr,
		hostsPath:   hostsPath,
		sites:       sites,
		log:         lg,
		entries:     map[string]string{},
		results:     map[string]speedtest.Result{},
		lastAt:      map[string]time.Time{},
		enabled:     map[string]bool{},
		testing:     map[string]bool{},
		domTesting:  map[string]bool{},
		domErr:      map[string]string{},
		siteErr:     map[string]string{},
		runs:        map[string]int{},
		cancels:     map[string]context.CancelFunc{},
		healthFails: map[string]int{},
		healthRunAt: map[string]time.Time{},
		healthLogAt: map[string]time.Time{},
	}
	for _, site := range sites {
		s.enabled[site.Name] = site.Enabled
	}
	// 继承 hosts 标记块中已生效的条目作为"上次成功结果":
	// 重启后若新测速部分/全部失败,保守沿用旧条目而不把可用加速清空。
	// 同时以 hosts 真值恢复站点启用状态:标记块里存在某站点任一域名即视为
	// 该站点处于开启状态,避免"hosts 已加速但界面显示未开启"的状态不一致。
	if live, err := hosts.ParseBlock(hostsPath); err == nil {
		for domain, ip := range live {
			s.entries[domain] = ip
			s.results[domain] = speedtest.Result{Domain: domain, BestIP: ip}
		}
		for _, site := range sites {
			for _, d := range site.Domains {
				if _, ok := live[d.Name]; ok {
					s.enabled[site.Name] = true
					break
				}
			}
		}
	}
	s.handler = s.routes()
	s.measure = s.measureDomain
	return s, nil
}

// routes 构建 HTTP 路由表。
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(ui.IndexHTML) //nolint:errcheck
	})

	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/toggle", s.handleToggle)
	mux.HandleFunc("/api/refresh", s.handleRefresh)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/port", s.handlePort)
	return mux
}

// Start 阻塞启动 HTTP 服务。
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.ListenAddr())
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.handler}
	s.httpMu.Lock()
	s.Addr = ln.Addr().String()
	s.httpLn = ln
	s.httpSrv = srv
	s.httpMu.Unlock()

	s.log.OKf("Web 界面启动: http://%s", s.ListenAddr())
	go s.healthLoop()
	go func() {
		// 启动后补测:hosts 中已开启但存在未生效域名的站点,后台自动补齐
		time.Sleep(2 * time.Second)
		s.startupRefresh()
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// ListenAddr 返回当前管理界面监听地址(并发安全)。
func (s *Server) ListenAddr() string {
	s.httpMu.Lock()
	defer s.httpMu.Unlock()
	return s.Addr
}

// Rebind 在运行期切换管理界面监听地址:先成功监听新地址,再关闭旧监听;
// 监听失败时保持旧地址不变并返回错误。
func (s *Server) Rebind(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	newSrv := &http.Server{Handler: s.handler}

	s.httpMu.Lock()
	oldLn, oldSrv := s.httpLn, s.httpSrv
	s.Addr = addr
	s.httpLn = ln
	s.httpSrv = newSrv
	s.httpMu.Unlock()

	go func() { _ = newSrv.Serve(ln) }()
	if oldLn != nil {
		_ = oldLn.Close() // 立即停止接受旧端口新连接
	}
	if oldSrv != nil {
		// 留出时间把当前修改端口的响应写回浏览器,再回收旧连接
		go func() {
			time.Sleep(2 * time.Second)
			_ = oldSrv.Close()
		}()
	}
	return nil
}

// handleState 返回全部状态(GET)。
func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.writeState(w)
}

// writeState 渲染当前状态(内部调用,不做方法检查)。
func (s *Server) writeState(w http.ResponseWriter) {
	// 先读 hosts(其内部有 hostsMu),再进 s.mu,保持锁顺序 hostsMu -> s.mu
	live := s.liveHosts()

	s.mu.Lock()
	out := make([]siteStatus, 0, len(s.sites))
	for _, site := range s.sites {
		st := siteStatus{
			Name:     site.Name,
			Enabled:  s.enabled[site.Name],
			Mode:     "off",
			LastTest: "",
			Testing:  s.testing[site.Name],
			Error:    s.siteErr[site.Name],
			Domains:  make([]domainStatus, 0, len(site.Domains)),
		}
		if s.enabled[site.Name] {
			st.Mode = "hosts"
		}
		var sum, n int
		var last time.Time
		for _, d := range site.Domains {
			ds := domainStatus{
				Name:    d.Name,
				Purpose: d.Purpose,
				Testing: s.domTesting[d.Name],
				Error:   s.domErr[d.Name],
			}
			// 真值:hosts 文件中真实存在的条目
			if ip, ok := live[d.Name]; ok {
				ds.IP = ip
				ds.InHosts = true
			}
			if res, ok := s.results[d.Name]; ok {
				ds.TestIP = res.BestIP
				ds.Latency = res.Latency
				ds.Backup = res.BackupIP
				if res.Latency > 0 {
					sum += res.Latency
					n++
				}
			}
			if la, ok := s.lastAt[d.Name]; ok && !la.IsZero() {
				ds.LastTest = la.Format(time.RFC3339)
				if la.After(last) {
					last = la
				}
			}
			st.Domains = append(st.Domains, ds)
		}
		if n > 0 {
			st.AvgMS = sum / n
		}
		if !last.IsZero() {
			st.LastTest = last.Format(time.RFC3339)
		}
		out = append(out, st)
	}
	path := s.hostsPath
	s.mu.Unlock()

	writeJSON(w, map[string]any{
		"sites":    out,
		"hosts":    path,
		"platform": platform(),
		"admin":    isAdmin(),
		"addr":     s.ListenAddr(),
		"docker":   inContainer(),
		"version":  Version,
	})
}

// liveHosts 解析 hosts 文件中的标记块(真实生效条目,真值)。
func (s *Server) liveHosts() map[string]string {
	s.hostsMu.Lock()
	defer s.hostsMu.Unlock()
	entries, err := hosts.ParseBlock(s.hostsPath)
	if err != nil {
		return map[string]string{}
	}
	return entries
}

// handleToggle 开启/关闭某站点。
func (s *Server) handleToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Site    string `json:"site"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.siteExists(req.Site) {
		http.Error(w, "unknown site", http.StatusBadRequest)
		return
	}

	if req.Enabled {
		s.mu.Lock()
		s.enabled[req.Site] = true
		s.mu.Unlock()
		// 异步测速:立即返回"测速中"状态,各域名结果在后台逐项实时回写,
		// 界面轮询可看到"测速中 → 已生效/失败"的完整过渡。
		s.log.OKf("已开启 %s(hosts 直连,正在后台测速)", req.Site)
		s.startMeasure(req.Site)
	} else {
		s.mu.Lock()
		s.enabled[req.Site] = false
		delete(s.siteErr, req.Site)
		s.mu.Unlock()
		s.cancelMeasure(req.Site)
		if err := s.rebuildHosts(); err != nil {
			// 关闭失败:回滚开关状态
			s.mu.Lock()
			s.enabled[req.Site] = true
			s.siteErr[req.Site] = "还原 hosts 失败: " + err.Error()
			s.mu.Unlock()
			s.log.Errf("关闭 %s 还原 hosts 失败: %v", req.Site, err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.log.OKf("已关闭 %s(hosts 已还原)", req.Site)
	}
	// 返回最新状态
	s.writeState(w)
}

// handleRefresh 重新测速某站点。
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Site string `json:"site"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.siteExists(req.Site) {
		http.Error(w, "unknown site", http.StatusBadRequest)
		return
	}
	// 异步测速:立即返回,界面轮询实时显示逐域结果
	s.log.OKf("开始刷新 %s 的加速 IP", req.Site)
	s.startMeasure(req.Site)
	s.writeState(w)
}

// handlePort 修改本机管理界面监听端口(POST {port})。
// 仅影响 127.0.0.1 上的管理界面,与代理无关;成功后旧端口关闭、新端口立即生效。
func (s *Server) handlePort(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 容器内端口由 Docker 端口映射(-p)与启动参数 -addr 决定,界面内热改端口
	// 会导致宿主机映射失效、管理页失联,因此直接拒绝。
	if inContainer() {
		http.Error(w, "容器环境中请在 docker run/compose 中调整端口映射,并通过启动参数 -addr 指定容器内监听端口", http.StatusBadRequest)
		return
	}
	var req struct {
		Port int `json:"port"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Port < 1024 || req.Port > 65535 {
		http.Error(w, "端口必须在 1024–65535 之间", http.StatusBadRequest)
		return
	}

	cur := s.ListenAddr()
	host, _, err := net.SplitHostPort(cur)
	if err != nil || host == "" {
		host = "127.0.0.1"
	}
	newAddr := net.JoinHostPort(host, strconv.Itoa(req.Port))
	if newAddr != cur {
		if err := s.Rebind(newAddr); err != nil {
			s.log.Warnf("修改管理端口为 %d 失败: %v", req.Port, err)
			http.Error(w, fmt.Sprintf("无法监听端口 %d(可能已被占用): %v", req.Port, err), http.StatusConflict)
			return
		}
		if s.SettingsFile != "" {
			if err := config.SaveAddr(s.SettingsFile, newAddr); err != nil {
				s.log.Warnf("保存端口设置失败: %v", err)
			}
		}
		s.log.OKf("管理界面端口已修改为 %s", newAddr)
	}
	writeJSON(w, map[string]any{"addr": newAddr, "port": req.Port})
}

// handleLogs 返回最近日志。
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	n := 200
	writeJSON(w, map[string]any{"lines": s.log.Lines(n)})
}

// siteExists 判断站点是否存在。
func (s *Server) siteExists(name string) bool {
	for _, site := range s.sites {
		if site.Name == name {
			return true
		}
	}
	return false
}

// siteByName 按名称取站点。
func (s *Server) siteByName(name string) *config.Site {
	for i := range s.sites {
		if s.sites[i].Name == name {
			return &s.sites[i]
		}
	}
	return nil
}

// startMeasure 启动(或重启)某站点的后台测速任务。
// 同一站点同一时刻只保留一个任务:再次触发会取消旧任务并递增代次,
// 旧任务后续结果不会回写状态。
func (s *Server) startMeasure(siteName string) {
	site := s.siteByName(siteName)
	if site == nil {
		return
	}
	s.mu.Lock()
	if cancel := s.cancels[siteName]; cancel != nil {
		cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancels[siteName] = cancel
	s.runs[siteName]++
	gen := s.runs[siteName]
	s.testing[siteName] = true
	delete(s.siteErr, siteName)
	for _, d := range site.Domains {
		s.domTesting[d.Name] = true
		delete(s.domErr, d.Name)
		delete(s.healthFails, d.Name)
	}
	s.mu.Unlock()

	go s.runMeasure(ctx, site, gen)
}

// cancelMeasure 取消某站点在途测速并清理"测速中"标记。
func (s *Server) cancelMeasure(siteName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.cancels[siteName]; cancel != nil {
		cancel()
		delete(s.cancels, siteName)
	}
	s.runs[siteName]++
	s.testing[siteName] = false
	if site := s.siteByName(siteName); site != nil {
		for _, d := range site.Domains {
			delete(s.domTesting, d.Name)
			delete(s.domErr, d.Name)
			delete(s.healthFails, d.Name)
		}
	}
}

// startupRefresh 启动后检查:已开启但 hosts 中缺少部分域名的站点自动补测。
// 仅补测"有缺口"的站点,全部生效的站点交给后台健康巡检,不重复打扰网络。
func (s *Server) startupRefresh() {
	for _, site := range s.sites {
		s.mu.Lock()
		enabled := s.enabled[site.Name]
		testing := s.testing[site.Name]
		missing := false
		if enabled && !testing {
			for _, d := range site.Domains {
				if s.entries[d.Name] == "" {
					missing = true
					break
				}
			}
		}
		s.mu.Unlock()
		if enabled && !testing && missing {
			s.log.Warnf("%s 启动恢复:存在未生效域名,正在后台补测", site.Name)
			s.startMeasure(site.Name)
		}
	}
}

// healthLoop 后台定时巡检已开启站点的 hosts IP 可用性。
// 线路变化/节点失效时自动重新测速并切换 IP,解决"时好时坏、访问不稳定"。
func (s *Server) healthLoop() {
	t := time.NewTicker(healthInterval)
	defer t.Stop()
	for range t.C {
		s.healthTick()
	}
}

// healthTick 巡检一轮:对当前 hosts 中每个已生效 IP 做 TLS/HTTP 校验;
// 某站点出现连续 healthFailLimit 次不可用的域名时,自动触发该站点重新测速。
// 巡检结果不写域名级运行日志,只记录站点级汇总。
func (s *Server) healthTick() {
	type target struct{ site, domain, ip string }

	live := s.liveHosts()
	s.mu.Lock()
	var targets []target
	for _, site := range s.sites {
		if !s.enabled[site.Name] || s.testing[site.Name] {
			continue
		}
		for _, d := range site.Domains {
			if s.domTesting[d.Name] {
				continue
			}
			// 以 hosts 中的真实 IP 为准;hosts 缺失时回退到内存记录
			ip := live[d.Name]
			if ip == "" {
				ip = s.entries[d.Name]
			}
			if ip != "" {
				targets = append(targets, target{site.Name, d.Name, ip})
			}
		}
	}
	s.mu.Unlock()
	if len(targets) == 0 {
		return
	}

	bad := make(map[string]int) // site -> 本轮达到失败阈值的域名数
	var badMu sync.Mutex
	var wg sync.WaitGroup
	for _, t := range targets {
		t := t
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			ok := healthCheckIP(ctx, t.domain, t.ip)
			cancel()

			s.mu.Lock()
			if ok {
				delete(s.healthFails, t.domain)
				// 当前 IP 恢复可用:清掉之前的失败标记(仅当 IP 未变)
				if s.entries[t.domain] == t.ip && !s.domTesting[t.domain] {
					delete(s.domErr, t.domain)
				}
				s.mu.Unlock()
				return
			}
			s.healthFails[t.domain]++
			n := s.healthFails[t.domain]
			s.mu.Unlock()

			if n >= healthFailLimit {
				badMu.Lock()
				bad[t.site]++
				badMu.Unlock()
			}
		}()
	}
	wg.Wait()

	for siteName, n := range bad {
		s.mu.Lock()
		skip := !s.enabled[siteName] || s.testing[siteName] ||
			time.Since(s.healthRunAt[siteName]) < healthCooldown
		logIt := false
		if !skip {
			s.healthRunAt[siteName] = time.Now()
			if time.Since(s.healthLogAt[siteName]) >= 2*time.Minute {
				s.healthLogAt[siteName] = time.Now()
				logIt = true
			}
		}
		s.mu.Unlock()
		if skip {
			continue
		}
		if logIt {
			s.log.Warnf("%s 自动巡检:检测到 %d 个域名线路异常,开始自动重新测速", siteName, n)
		}
		s.startMeasure(siteName)
	}
}

// isCurrent 判断某站点的测速代次是否仍是最新。
func (s *Server) isCurrent(siteName string, gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[siteName] == gen
}

// runMeasure 并发测速站点下全部域名,每完成一个域名立即回写状态并落盘 hosts
// (加速总览清单实时显示 IP/延迟/生效状态),全部结束后汇总收尾。
func (s *Server) runMeasure(ctx context.Context, site *config.Site, gen int) {
	const workers = 4
	jobs := make(chan config.Domain)
	var wg sync.WaitGroup
	var success, failed atomic.Int32

	worker := func() {
		defer wg.Done()
		for d := range jobs {
			if ctx.Err() != nil {
				return
			}
			ip, res, err := s.measure(ctx, d.Name)
			if ctx.Err() != nil || !s.isCurrent(site.Name, gen) {
				return
			}
			if err != nil {
				failed.Add(1)
				s.recordDomainFailure(d.Name, err.Error())
				continue
			}
			success.Add(1)
			s.recordDomainSuccess(d.Name, ip, res, time.Now())
			// 逐域名实时落盘 hosts:该域名测完立即生效,加速总览同时显示真实 IP 与生效状态
			if err := s.rebuildHosts(); err != nil {
				s.mu.Lock()
				if s.runs[site.Name] == gen {
					s.siteErr[site.Name] = "更新 hosts 失败: " + err.Error()
				}
				s.mu.Unlock()
			}
		}
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go worker()
	}
	for _, d := range site.Domains {
		if ctx.Err() != nil {
			break
		}
		select {
		case jobs <- d:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil || !s.isCurrent(site.Name, gen) {
		return
	}
	s.finishMeasure(site.Name, gen, int(success.Load()), int(failed.Load()))
}

// measureDomain 采集 + 测速单个域名;偶发失败重试一次。
// 返回给界面/日志的错误统一为简洁中文摘要(详细技术原因放在括号内)。
func (s *Server) measureDomain(ctx context.Context, domain string) (string, speedtest.Result, error) {
	cands, err := collector.CollectContext(ctx, domain)
	if err != nil {
		return "", speedtest.Result{}, fmt.Errorf("未获取到候选 IP")
	}
	res, err := speedtest.TestContext(ctx, domain, candidateIPs(cands))
	if err != nil && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
			res, err = speedtest.TestContext(ctx, domain, candidateIPs(cands))
		}
	}
	if err != nil {
		msg := "候选 IP 均不可用"
		switch {
		case strings.Contains(err.Error(), "TLS/HTTP"):
			msg = "TLS 校验全部失败(线路可能被阻断)"
		case strings.Contains(err.Error(), "candidates failed"):
			msg = "候选 IP 无法连接(443 超时或被重置)"
		}
		return "", speedtest.Result{}, fmt.Errorf("%s", msg)
	}
	return res.BestIP, res, nil
}

// finishMeasure 写 hosts 并收尾站点/域名测试状态。
func (s *Server) finishMeasure(siteName string, gen int, success, failed int) {
	writeErr := s.rebuildHosts()

	s.mu.Lock()
	if s.runs[siteName] != gen {
		s.mu.Unlock()
		return
	}
	site := s.siteByName(siteName)
	s.testing[siteName] = false
	delete(s.cancels, siteName)
	if site != nil {
		for _, d := range site.Domains {
			delete(s.domTesting, d.Name)
		}
	}
	if writeErr != nil {
		s.siteErr[siteName] = "更新 hosts 失败: " + writeErr.Error()
	} else {
		switch {
		case failed > 0 && success == 0:
			s.siteErr[siteName] = fmt.Sprintf("全部 %d 个域名测速失败,hosts 未写入;请检查网络后点击「立即刷新 IP」重试", failed)
		case failed > 0:
			s.siteErr[siteName] = fmt.Sprintf("%d 个域名测速失败,其余已更新(详见下方清单)", failed)
		default:
			delete(s.siteErr, siteName)
		}
	}
	s.mu.Unlock()

	if writeErr != nil {
		s.log.Errf("%s 测速完成,但更新 hosts 失败: %v", siteName, writeErr)
		return
	}
	switch {
	case failed > 0:
		// 只在运行日志里记站点级汇总,域名级明细实时显示在加速总览清单中
		s.log.Warnf("%s 测速完成:%d 项成功,%d 项失败(未生效或沿用上次结果,详见加速总览)", siteName, success, failed)
	default:
		s.log.OKf("%s 测速完成,hosts 已更新(%d 项)", siteName, success)
	}
}

// recordDomainSuccess 实时记录单个域名的测速成功结果(不写运行日志)。
func (s *Server) recordDomainSuccess(domain, ip string, res speedtest.Result, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[domain] = ip
	s.results[domain] = res
	s.lastAt[domain] = at
	delete(s.domErr, domain)
	delete(s.domTesting, domain)
	delete(s.healthFails, domain)
}

// recordDomainFailure 记录单个域名本次测速失败原因;保留其上次成功结果
// (entries/results 不删除),避免刷新失败把原本生效的 hosts 条目冲掉。
// 同时更新 lastAt,让"上次测速"反映最近一次尝试时间(即使失败)。
func (s *Server) recordDomainFailure(domain, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.domErr[domain] = msg
	s.lastAt[domain] = time.Now()
	delete(s.domTesting, domain)
	delete(s.healthFails, domain)
}

// rebuildHosts 按已开启站点重建 hosts 标记块。
// 用 hostsMu 串行化整个"快照状态 → 比对 → 写入"过程,避免 github/dockerhub
// 并发测速完成时互相覆盖 hosts 条目。
func (s *Server) rebuildHosts() error {
	s.hostsMu.Lock()
	defer s.hostsMu.Unlock()

	s.mu.Lock()
	desired := map[string]string{}
	for _, site := range s.sites {
		if !s.enabled[site.Name] {
			continue
		}
		for _, d := range site.Domains {
			if ip, ok := s.entries[d.Name]; ok && ip != "" {
				desired[d.Name] = ip
			}
		}
	}
	path := s.hostsPath
	s.mu.Unlock()

	live, _ := hosts.ParseBlock(path)
	if len(desired) == 0 {
		if len(live) == 0 {
			return nil // 无需还原,不触碰 hosts
		}
		return removeHostsElevated(path) // 全部关闭:还原
	}
	if sameEntries(live, desired) {
		return nil // contents 一致:不重复改写 hosts
	}
	return writeHostsElevated(path, desired)
}

// sameEntries 判断两个 hosts 映射是否完全一致。
func sameEntries(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func candidateIPs(cands []collector.Candidate) []string {
	ips := make([]string, len(cands))
	for i, c := range cands {
		ips[i] = c.IP
	}
	return ips
}

func platform() string {
	return runtime.GOOS
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}
