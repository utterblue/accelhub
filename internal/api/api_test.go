package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"accelhub/internal/config"
	"accelhub/internal/hosts"
	"accelhub/internal/speedtest"
)

// newTestServer 创建指向临时 hosts 的测试服务(不真正写系统 hosts)。
func newTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("# test hosts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "domains.yaml")
	cfg := `sites:
  - name: github
    enabled: true
    domains:
      - name: github.com
        purpose: "主页"
      - name: api.github.com
        purpose: "API"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New("127.0.0.1:0", cfgPath, hostsPath, "")
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestStateEndpoint(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	rec := httptest.NewRecorder()
	srv.handleState(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp struct {
		Sites []siteStatus `json:"sites"`
		Hosts string       `json:"hosts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Sites) != 1 || resp.Sites[0].Name != "github" {
		t.Fatalf("sites = %+v", resp.Sites)
	}
	if len(resp.Sites[0].Domains) != 2 {
		t.Errorf("domains = %d", len(resp.Sites[0].Domains))
	}
	if resp.Hosts == "" {
		t.Error("hosts path missing")
	}
}

func TestToggleUnknownSite(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/toggle",
		nil)
	rec := httptest.NewRecorder()
	// 直接调用 handler(绕过真实网络测速:未知站点应在测速前被拒绝)
	srv.handleToggle(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown site should be rejected, got %d", rec.Code)
	}
}

// TestChangePort 验证运行期修改管理端口:新端口立即生效,非法端口被拒绝。
func TestChangePort(t *testing.T) {
	srv := newTestServer(t) // Addr = 127.0.0.1:0
	settingsFile := filepath.Join(t.TempDir(), "AccelHub", "settings.json")
	srv.SettingsFile = settingsFile
	go func() { _ = srv.Start() }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && srv.ListenAddr() == "127.0.0.1:0" {
		time.Sleep(20 * time.Millisecond)
	}
	oldAddr := srv.ListenAddr()
	if oldAddr == "127.0.0.1:0" || oldAddr == "" {
		t.Fatalf("服务未启动: %q", oldAddr)
	}

	// 预留一个空闲端口
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	newPort := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	// 非法端口(小于 1024)应被拒绝且不影响现有监听
	bad, err := http.Post("http://"+oldAddr+"/api/port", "application/json", bytes.NewReader([]byte(`{"port":80}`)))
	if err != nil {
		t.Fatal(err)
	}
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法端口状态码 = %d, want 400", bad.StatusCode)
	}

	resp, err := http.Post("http://"+oldAddr+"/api/port", "application/json",
		bytes.NewReader([]byte(fmt.Sprintf(`{"port":%d}`, newPort))))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("修改端口失败: status=%d body=%s", resp.StatusCode, body)
	}
	wantAddr := fmt.Sprintf("127.0.0.1:%d", newPort)
	if got := srv.ListenAddr(); got != wantAddr {
		t.Fatalf("ListenAddr = %q, want %q", got, wantAddr)
	}
	if saved := config.LoadSavedAddr(settingsFile); saved != wantAddr {
		t.Errorf("端口设置未持久化: %q, want %q", saved, wantAddr)
	}

	// 新端口应可访问,旧端口停止监听
	var st map[string]any
	ok := false
	for i := 0; i < 30 && !ok; i++ {
		r, err := http.Get("http://" + wantAddr + "/api/state")
		if err == nil {
			json.NewDecoder(r.Body).Decode(&st)
			r.Body.Close()
			ok = r.StatusCode == http.StatusOK
		}
		if !ok {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !ok {
		t.Fatalf("新端口 %s 无法访问", wantAddr)
	}
	if st["addr"] != wantAddr {
		t.Errorf("state.addr = %v, want %s", st["addr"], wantAddr)
	}
	// 用禁用 keep-alive 的客户端验证旧端口不再接受新连接
	fresh := &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	if r, err := fresh.Get("http://" + oldAddr + "/api/state"); err == nil {
		r.Body.Close()
		t.Errorf("旧端口 %s 仍可访问", oldAddr)
	}
}

// TestContainerPortLocked 验证容器环境下状态标记 docker=true 且禁止界面热改端口。
func TestContainerPortLocked(t *testing.T) {
	t.Setenv("ACCELHUB_DOCKER", "1")
	srv := newTestServer(t)

	rec := httptest.NewRecorder()
	srv.handleState(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st["docker"] != true {
		t.Errorf("state.docker = %v, want true", st["docker"])
	}

	rec = httptest.NewRecorder()
	body := bytes.NewReader([]byte(`{"port":18080}`))
	srv.handlePort(rec, httptest.NewRequest(http.MethodPost, "/api/port", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("容器内修改端口状态码 = %d, want 400", rec.Code)
	}
}

// TestRecordDomainKeepsOtherSites 验证刷新一个站点不会清空另一个站点的数据。
func TestRecordDomainKeepsOtherSites(t *testing.T) {
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("# test hosts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "domains.yaml")
	cfg := `sites:
  - name: github
    enabled: true
    domains:
      - name: github.com
        purpose: "主页"
  - name: dockerhub
    enabled: true
    domains:
      - name: registry-1.docker.io
        purpose: "Registry"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New("127.0.0.1:0", cfgPath, hostsPath, "")
	if err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 12, 21, 15, 3, 5, 0, time.Local)
	srv.recordDomainSuccess("github.com", "140.82.112.3",
		speedtest.Result{Domain: "github.com", BestIP: "140.82.112.3", BackupIP: "140.82.112.4", Latency: 88}, t1)
	t2 := t1.Add(2 * time.Minute)
	srv.recordDomainSuccess("registry-1.docker.io", "44.208.254.194",
		speedtest.Result{Domain: "registry-1.docker.io", BestIP: "44.208.254.194", BackupIP: "3.211.1.10", Latency: 120}, t2)

	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	rec := httptest.NewRecorder()
	srv.handleState(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp struct {
		Sites []siteStatus `json:"sites"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Sites) != 2 {
		t.Fatalf("sites = %d", len(resp.Sites))
	}
	gh, dh := resp.Sites[0], resp.Sites[1]
	if gh.Domains[0].Latency != 88 || gh.Domains[0].Backup != "140.82.112.4" {
		t.Errorf("github 数据丢失: %+v", gh.Domains[0])
	}
	if dh.Domains[0].Latency != 120 || dh.Domains[0].Backup != "3.211.1.10" {
		t.Errorf("dockerhub 数据异常: %+v", dh.Domains[0])
	}
	if gh.LastTest != t1.Format(time.RFC3339) {
		t.Errorf("github lastTest = %q, want %q", gh.LastTest, t1.Format(time.RFC3339))
	}
	if dh.LastTest != t2.Format(time.RFC3339) {
		t.Errorf("dockerhub lastTest = %q, want %q", dh.LastTest, t2.Format(time.RFC3339))
	}
}

func TestLogsEndpoint(t *testing.T) {
	srv := newTestServer(t)
	srv.log.Infof("test log line")
	req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
	rec := httptest.NewRecorder()
	srv.handleLogs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp struct {
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Lines) == 0 {
		t.Error("no log lines returned")
	}
}

// TestPartialFailureKeepsPreviousHosts 验证刷新时部分域名失败:
//   - 成功域名实时更新 IP/延迟;
//   - 失败域名保留上次成功结果与 hosts 条目(保守策略),并带出失败原因;
//   - 域名级测速结果只进状态,不写入运行日志。
func TestPartialFailureKeepsPreviousHosts(t *testing.T) {
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("# test hosts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "domains.yaml")
	cfg := `sites:
  - name: github
    enabled: false
    domains:
      - name: github.com
        purpose: "主页"
      - name: api.github.com
        purpose: "API"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New("127.0.0.1:0", cfgPath, hostsPath, "")
	if err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 12, 22, 8, 0, 0, 0, time.Local)
	srv.mu.Lock()
	srv.enabled["github"] = true
	srv.mu.Unlock()
	srv.recordDomainSuccess("github.com", "140.82.121.4",
		speedtest.Result{Domain: "github.com", BestIP: "140.82.121.4", BackupIP: "140.82.121.5", Latency: 88}, t1)
	srv.recordDomainSuccess("api.github.com", "140.82.113.6",
		speedtest.Result{Domain: "api.github.com", BestIP: "140.82.113.6", BackupIP: "140.82.113.7", Latency: 103}, t1)
	if err := srv.rebuildHosts(); err != nil {
		t.Fatal(err)
	}

	// 第二轮:github.com 成功换新 IP,api.github.com 失败
	srv.mu.Lock()
	srv.testing["github"] = true
	srv.domTesting["github.com"] = true
	srv.domTesting["api.github.com"] = true
	srv.mu.Unlock()
	t2 := t1.Add(time.Minute)
	srv.recordDomainSuccess("github.com", "140.82.121.9",
		speedtest.Result{Domain: "github.com", BestIP: "140.82.121.9", BackupIP: "140.82.121.10", Latency: 66}, t2)
	srv.recordDomainFailure("api.github.com", "speedtest api.github.com: all 2 candidates failed")
	srv.mu.Lock()
	srv.testing["github"] = false
	srv.mu.Unlock()
	if err := srv.rebuildHosts(); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.handleState(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	var resp struct {
		Sites []siteStatus `json:"sites"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	gh := resp.Sites[0]
	if gh.Testing {
		t.Error("站点仍在测速中")
	}
	d0, d1 := gh.Domains[0], gh.Domains[1]
	if d0.IP != "140.82.121.9" || d0.TestIP != "140.82.121.9" || !d0.InHosts || d0.Latency != 66 || d0.Testing || d0.Error != "" {
		t.Errorf("成功域名状态异常: %+v", d0)
	}
	if d1.IP != "140.82.113.6" || d1.TestIP != "140.82.113.6" || !d1.InHosts || d1.Latency != 103 || d1.Backup != "140.82.113.7" {
		t.Errorf("失败域名未保留上次成功结果: %+v", d1)
	}
	if d1.Error == "" {
		t.Error("失败域名应带出失败原因")
	}
	if d0.LastTest != t2.Format(time.RFC3339) {
		t.Errorf("github.com lastTest = %q, want %q", d0.LastTest, t2.Format(time.RFC3339))
	}
	// 失败域名的"上次测速"更新为最近一次尝试时间(不再停留在上次成功时间)
	if d1.LastTest == "" || d1.LastTest == t1.Format(time.RFC3339) {
		t.Errorf("api.github.com lastTest 应更新为最近尝试时间, got %q", d1.LastTest)
	}

	live, err := hosts.ParseBlock(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if live["github.com"] != "140.82.121.9" || live["api.github.com"] != "140.82.113.6" {
		t.Errorf("hosts 条目异常: %v", live)
	}
	if lines := srv.log.Lines(50); len(lines) != 0 {
		t.Errorf("域名测速明细不应写入运行日志: %v", lines)
	}
}

// TestStartupInfersEnabledFromHosts 验证重启后按 hosts 标记块恢复站点启用状态,
// 不会出现"hosts 已加速但界面显示未开启"的不一致。
func TestStartupInfersEnabledFromHosts(t *testing.T) {
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	content := "# user hosts\n" + hosts.BeginMarker + "\n140.82.121.4 github.com\n" + hosts.EndMarker + "\n"
	if err := os.WriteFile(hostsPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "domains.yaml")
	cfg := `sites:
  - name: github
    enabled: false
    domains:
      - name: github.com
        purpose: "主页"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New("127.0.0.1:0", cfgPath, hostsPath, "")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.handleState(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	var resp struct {
		Sites []siteStatus `json:"sites"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	gh := resp.Sites[0]
	if !gh.Enabled {
		t.Error("hosts 标记块存在时站点应恢复为已开启")
	}
	d := gh.Domains[0]
	if !d.InHosts || d.IP != "140.82.121.4" || d.TestIP != "140.82.121.4" {
		t.Errorf("域名状态未恢复: %+v", d)
	}
}

// TestAllFailedSetsSiteError 验证全部域名测速失败时给出站点级失败摘要,
// 供界面显示"已开启 · 未生效"并解释原因。
func TestAllFailedSetsSiteError(t *testing.T) {
	srv := newTestServer(t)
	srv.mu.Lock()
	srv.enabled["github"] = true
	srv.runs["github"] = 1
	srv.testing["github"] = true
	srv.mu.Unlock()

	srv.finishMeasure("github", 1, 0, 2)

	rec := httptest.NewRecorder()
	srv.handleState(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	var resp struct {
		Sites []siteStatus `json:"sites"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	gh := resp.Sites[0]
	if gh.Testing {
		t.Error("测速结束后 testing 应为 false")
	}
	if gh.Error == "" {
		t.Fatal("全部失败时应设置站点级错误摘要")
	}
	if !strings.Contains(gh.Error, "全部 2 个域名测速失败") {
		t.Errorf("站点级错误摘要 = %q", gh.Error)
	}
}

// TestHealthTickAutoRemeasures 验证后台巡检:当前 IP 连续不可用时自动触发重新测速,
// 新 IP 写入 hosts;日志只记站点级汇总,不含域名级测速明细。
func TestHealthTickAutoRemeasures(t *testing.T) {
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	content := "# user hosts\n" + hosts.BeginMarker + "\n140.82.121.4 github.com\n" + hosts.EndMarker + "\n"
	if err := os.WriteFile(hostsPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "domains.yaml")
	cfg := `sites:
  - name: github
    enabled: false
    domains:
      - name: github.com
        purpose: "主页"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New("127.0.0.1:0", cfgPath, hostsPath, "")
	if err != nil {
		t.Fatal(err)
	}

	oldCheck, oldLimit, oldCooldown := healthCheckIP, healthFailLimit, healthCooldown
	defer func() {
		healthCheckIP, healthFailLimit, healthCooldown = oldCheck, oldLimit, oldCooldown
	}()
	healthCheckIP = func(context.Context, string, string) bool { return false }
	healthFailLimit = 2
	healthCooldown = 0
	srv.measure = func(_ context.Context, domain string) (string, speedtest.Result, error) {
		return "140.82.121.9", speedtest.Result{Domain: domain, BestIP: "140.82.121.9", Latency: 50}, nil
	}

	// 第一轮:失败计数 1,未达阈值,不重测
	srv.healthTick()
	srv.mu.Lock()
	if srv.testing["github"] || srv.healthFails["github.com"] != 1 {
		t.Errorf("第一轮不应触发重测: testing=%v fails=%d", srv.testing["github"], srv.healthFails["github.com"])
	}
	srv.mu.Unlock()

	// 第二轮:达到阈值,自动重测并写入新 IP
	srv.healthTick()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		busy := srv.testing["github"]
		srv.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	live, err := hosts.ParseBlock(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if live["github.com"] != "140.82.121.9" {
		t.Errorf("巡检自动重测后 hosts 未更新: %v", live)
	}
	lines := srv.log.Lines(50)
	if len(lines) == 0 || !strings.Contains(strings.Join(lines, "\n"), "自动巡检") {
		t.Errorf("缺少站点级巡检日志: %v", lines)
	}
	for _, ln := range lines {
		if strings.Contains(ln, "github.com") || strings.Contains(ln, "140.82.121") {
			t.Errorf("运行日志不应包含域名/测速 IP 明细: %q", ln)
		}
	}
}

// TestStartupRefreshFillsMissingDomains 验证启动时 hosts 只有部分域名时,
// 后台自动补测缺失域名并写入 hosts。
func TestStartupRefreshFillsMissingDomains(t *testing.T) {
	dir := t.TempDir()
	hostsPath := filepath.Join(dir, "hosts")
	content := "# user hosts\n" + hosts.BeginMarker + "\n140.82.121.4 github.com\n" + hosts.EndMarker + "\n"
	if err := os.WriteFile(hostsPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "domains.yaml")
	cfg := `sites:
  - name: github
    enabled: false
    domains:
      - name: github.com
        purpose: "主页"
      - name: api.github.com
        purpose: "API"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New("127.0.0.1:0", cfgPath, hostsPath, "")
	if err != nil {
		t.Fatal(err)
	}
	srv.measure = func(_ context.Context, domain string) (string, speedtest.Result, error) {
		ip := map[string]string{"github.com": "140.82.121.4", "api.github.com": "140.82.113.6"}[domain]
		return ip, speedtest.Result{Domain: domain, BestIP: ip, Latency: 60}, nil
	}
	srv.startupRefresh()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		busy := srv.testing["github"]
		srv.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	live, err := hosts.ParseBlock(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if live["github.com"] != "140.82.121.4" || live["api.github.com"] != "140.82.113.6" {
		t.Errorf("启动补测未补齐 hosts: %v", live)
	}
}
