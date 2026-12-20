package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
