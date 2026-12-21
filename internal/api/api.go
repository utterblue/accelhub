// Package api 提供 Web 管理界面的 HTTP 服务,仅绑定 127.0.0.1。
//
// 路由:
//   GET  /              内嵌 UI(go:embed)
//   GET  /api/state     站点/域名/当前 IP/延迟/模式
//   POST /api/toggle    开关某站点 {site, enabled}
//   POST /api/refresh   重测某站点 {site}
//   GET  /api/logs      最近日志
//
// 远程访问需经 fnOS 安全入口转发并启用 Token(M5 完善)。
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"sync"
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
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	IP      string `json:"ip"`      // hosts 文件中真实生效的 IP(真值)
	Latency int    `json:"latency"` // 毫秒
	Backup  string `json:"backup"`  // 备用 IP
	InHosts bool   `json:"inHosts"` // 加速是否真实生效(hosts 中存在该条目)
}

// siteStatus 站点级状态。
type siteStatus struct {
	Name     string         `json:"name"`
	Enabled  bool           `json:"enabled"`
	Mode     string         `json:"mode"` // hosts | off
	Domains  []domainStatus `json:"domains"`
	AvgMS    int            `json:"avgMs"`     // 平均延迟
	LastTest string         `json:"lastTest"`  // RFC3339
	Testing  bool           `json:"testing"`   // 正在测速中
}

// Version 当前版本号(构建时经 -ldflags "-X accelhub/internal/api.Version=..." 注入;
// 默认值供本地开发构建)。
var Version = "dev"

// Server 管理界面服务。
type Server struct {
	Addr      string
	hostsPath string
	sites     []config.Site
	log       *log.Logger

	// SettingsFile 管理界面端口设置持久化文件路径(为空则不持久化)。
	SettingsFile string

	mu      sync.Mutex
	entries map[string]string           // 域名 -> 当前 IP(全部已开启站点)
	results map[string]speedtest.Result // 域名 -> 最近测速结果
	lastAt  map[string]time.Time
	enabled map[string]bool // site -> enabled
	testing map[string]bool // site -> 正在测速

	handler http.Handler
	httpMu  sync.Mutex
	httpLn  net.Listener
	httpSrv *http.Server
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
		Addr:      addr,
		hostsPath: hostsPath,
		sites:     sites,
		log:       lg,
		entries:   map[string]string{},
		results:   map[string]speedtest.Result{},
		lastAt:    map[string]time.Time{},
		enabled:   map[string]bool{},
		testing:   map[string]bool{},
	}
	for _, site := range sites {
		s.enabled[site.Name] = site.Enabled
	}
	s.handler = s.routes()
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
	s.mu.Lock()
	out := make([]siteStatus, 0, len(s.sites))
	live := s.liveHosts()
	for _, site := range s.sites {
		st := siteStatus{
			Name:     site.Name,
			Enabled:  s.enabled[site.Name],
			Mode:     "off",
			LastTest: "",
			Testing:  s.testing[site.Name],
			Domains:  make([]domainStatus, 0, len(site.Domains)),
		}
		if s.enabled[site.Name] {
			st.Mode = "hosts"
		}
		var sum, n int
		var last time.Time
		for _, d := range site.Domains {
			ds := domainStatus{Name: d.Name, Purpose: d.Purpose}
			// 真值:hosts 文件中真实存在的条目
			if ip, ok := live[d.Name]; ok {
				ds.IP = ip
				ds.InHosts = true
			}
			if res, ok := s.results[d.Name]; ok {
				ds.Latency = res.Latency
				ds.Backup = res.BackupIP
				sum += res.Latency
				n++
				if la := s.lastAt[d.Name]; la.After(last) {
					last = la
				}
			}
			st.Domains = append(st.Domains, ds)
		}
		if n > 0 {
			st.AvgMS = sum / n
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

	s.mu.Lock()
	s.enabled[req.Site] = req.Enabled
	s.mu.Unlock()

	if req.Enabled {
		// 异步测速:立即返回"测速中"状态,后台完成测速与 hosts 写入,
		// 界面轮询可看到"测速中 → 生效中"的完整过渡(同步等待会让界面
		// 长时间无响应,测速期间也无法取消)。
		s.mu.Lock()
		s.testing[req.Site] = true
		s.mu.Unlock()
		go func() {
			if err := s.measureSite(req.Site); err != nil {
				s.log.Warnf("开启 %s 测速部分失败: %v", req.Site, err)
			}
			// measureSite 内部 defer 已清除 testing 标记
		}()
		s.log.OKf("已开启 %s(hosts 直连,正在后台测速)", req.Site)
	} else {
		if err := s.rebuildHosts(); err != nil {
			// 关闭失败:回滚开关状态
			s.mu.Lock()
			s.enabled[req.Site] = true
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
	var req struct{ Site string `json:"site"` }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.siteExists(req.Site) {
		http.Error(w, "unknown site", http.StatusBadRequest)
		return
	}
	// 异步测速:立即返回,界面轮询显示"测速中 → 完成"
	s.mu.Lock()
	s.testing[req.Site] = true
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.testing[req.Site] = false
			s.mu.Unlock()
		}()
		if err := s.measureSite(req.Site); err != nil {
			s.log.Warnf("刷新 %s: %v", req.Site, err)
			return
		}
		s.log.OKf("已刷新 %s 的加速 IP", req.Site)
	}()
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

// measureSite 对站点全部域名测速并重建 hosts 块。
// 注意:遍历 site.Domains 而非 EnabledDomains —— 站点开关是运行时状态
// (s.enabled),配置文件中的 enabled 仅是初始默认值。
func (s *Server) measureSite(siteName string) error {
	site := s.siteByName(siteName)
	if site == nil {
		return fmt.Errorf("unknown site %q", siteName)
	}

	// 标记测速中,供界面显示"测速中"而非"已生效"
	s.mu.Lock()
	s.testing[siteName] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.testing[siteName] = false
		s.mu.Unlock()
	}()

	newEntries := map[string]string{}
	newResults := map[string]speedtest.Result{}

	for _, d := range site.Domains {
		cands, err := collector.Collect(d.Name)
		if err != nil {
			s.log.Warnf("采集 %s 失败: %v", d.Name, err)
			continue
		}
		res, err := speedtest.Test(d.Name, candidateIPs(cands))
		if err != nil {
			// 网络抖动导致的偶发失败:重试一次
			s.log.Warnf("测速 %s 失败: %v(重试)", d.Name, err)
			time.Sleep(500 * time.Millisecond)
			res, err = speedtest.Test(d.Name, candidateIPs(cands))
		}
		if err != nil {
			s.log.Warnf("测速 %s 失败: %v", d.Name, err)
			continue
		}
		newEntries[d.Name] = res.BestIP
		newResults[d.Name] = res
		s.log.Infof("测速 %s → %s %dms", d.Name, res.BestIP, res.Latency)
	}

	s.applySiteResults(siteName, newEntries, newResults, time.Now())
	return s.rebuildHosts()
}

// applySiteResults 把单个站点的最新测速结果合并进全局状态。
// 只替换该站点自身域名的旧条目,保留其他站点的 entries/results/lastAt,
// 避免刷新/开启一个站点时把另一个站点已测得的数据清空。
func (s *Server) applySiteResults(siteName string, entries map[string]string, results map[string]speedtest.Result, at time.Time) {
	site := s.siteByName(siteName)
	if site == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range site.Domains {
		delete(s.entries, d.Name)
		delete(s.results, d.Name)
		delete(s.lastAt, d.Name)
	}
	for domain, ip := range entries {
		s.entries[domain] = ip
	}
	for domain, res := range results {
		s.results[domain] = res
		s.lastAt[domain] = at
	}
}

// rebuildHosts 按已开启站点重建 hosts 标记块。
func (s *Server) rebuildHosts() error {
	s.mu.Lock()
	enabled := map[string]bool{}
	for k, v := range s.enabled {
		enabled[k] = v
	}
	entries := map[string]string{}
	for _, site := range s.sites {
		if enabled[site.Name] {
			for _, d := range site.Domains {
				if ip, ok := s.entries[d.Name]; ok {
					entries[d.Name] = ip
				}
			}
		}
	}
	path := s.hostsPath
	s.mu.Unlock()

	if len(entries) == 0 {
		return removeHostsElevated(path) // 全部关闭:还原
	}
	return writeHostsElevated(path, entries)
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
