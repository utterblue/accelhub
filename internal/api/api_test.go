package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"accelhub/internal/config"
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

// TestApplySiteResultsKeepsOtherSites 验证刷新一个站点不会清空另一个站点的数据。
func TestApplySiteResultsKeepsOtherSites(t *testing.T) {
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
	srv.applySiteResults("github",
		map[string]string{"github.com": "140.82.112.3"},
		map[string]speedtest.Result{"github.com": {Domain: "github.com", BestIP: "140.82.112.3", BackupIP: "140.82.112.4", Latency: 88}},
		t1)
	t2 := t1.Add(2 * time.Minute)
	srv.applySiteResults("dockerhub",
		map[string]string{"registry-1.docker.io": "44.208.254.194"},
		map[string]speedtest.Result{"registry-1.docker.io": {Domain: "registry-1.docker.io", BestIP: "44.208.254.194", BackupIP: "3.211.1.10", Latency: 120}},
		t2)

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
