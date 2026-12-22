package collector

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestValidPublicIPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"140.82.121.4", true},
		{"127.0.0.1", false},  // 回环
		{"10.0.0.1", false},   // 私有
		{"172.16.0.1", false}, // 私有
		{"172.32.0.1", true},
		{"192.168.1.1", false}, // 私有
		{"169.254.1.1", false}, // 链路本地
		{"100.64.0.1", false},  // CGNAT
		{"100.127.255.1", false},
		{"100.63.255.255", true},
		{"0.0.0.0", false}, // 未指定
		{"::1", false},     // IPv6
		{"2001:4860:4860::8888", false},
		{"not-an-ip", false},
		{"", false},
	}
	for _, c := range cases {
		if got := validPublicIPv4(net.ParseIP(c.ip)); got != c.want {
			t.Errorf("validPublicIPv4(%q) = %v, want %v", c.ip, got, c.want)
		}
	}
}

func TestDohQueryFollowsCNAMEAndFiltersAAAA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		switch r.URL.Query().Get("name") {
		case "alias.test":
			fmt.Fprint(w, `{"Status":0,"Answer":[{"name":"alias.test.","type":5,"data":"target.test."}]}`)
		case "target.test":
			fmt.Fprint(w, `{"Status":0,"Answer":[`+
				`{"name":"target.test.","type":1,"data":"93.184.216.34"},`+
				`{"name":"target.test.","type":28,"data":"2606:2800:220:1:248:1893:25c8:1946"}]}`)
		default:
			fmt.Fprint(w, `{"Status":3}`)
		}
	}))
	defer srv.Close()

	ips, err := dohQuery(context.Background(), "alias.test", srv.URL)
	if err != nil {
		t.Fatalf("dohQuery: %v", err)
	}
	if len(ips) != 1 || ips[0] != "93.184.216.34" {
		t.Fatalf("ips = %v, want [93.184.216.34]", ips)
	}

	if _, err := dohQuery(context.Background(), "nx.test", srv.URL); err == nil {
		t.Error("rcode=3 应返回错误")
	}
}

// TestCollectEarlyReturn 验证 2 个来源应答后提前返回,不被不可达 DoH 拖满预算。
func TestCollectEarlyReturn(t *testing.T) {
	fast := func(ip string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/dns-json")
			fmt.Fprintf(w, `{"Status":0,"Answer":[{"name":"example.test.","type":1,"data":%q}]}`, ip)
		}))
	}
	s1 := fast("93.184.216.34")
	defer s1.Close()
	s2 := fast("1.1.1.1")
	defer s2.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // 模拟不可达/挂起的 DoH,直到请求被取消
	}))
	defer slow.Close()

	oldProviders := dohProviders
	oldBudget, oldGrace := collectBudget, collectGrace
	defer func() {
		dohProviders = oldProviders
		collectBudget, collectGrace = oldBudget, oldGrace
	}()
	dohProviders = []dohProvider{
		{"fast-1", "dnspod", s1.URL},
		{"fast-2", "alidns", s2.URL},
		{"slow", "cloudflare", slow.URL},
	}
	collectBudget = 2 * time.Second
	collectGrace = 80 * time.Millisecond

	start := time.Now()
	cands, err := CollectContext(context.Background(), "example.test")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("CollectContext: %v", err)
	}
	if elapsed > 800*time.Millisecond {
		t.Errorf("采集耗时 %v,应早返回而不是等待慢通道", elapsed)
	}
	got := map[string]bool{}
	for _, c := range cands {
		got[c.IP] = true
	}
	if !got["93.184.216.34"] || !got["1.1.1.1"] {
		t.Errorf("缺少快速来源结果: %v", cands)
	}
}

// TestCollectAlwaysIncludesSeeds 验证即使 DoH 只返回污染 IP,Docker Hub
// 域名的内置种子 IP 仍会进入候选(后续由 TLS 校验筛掉污染 IP)。
func TestCollectAlwaysIncludesSeeds(t *testing.T) {
	poison := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		fmt.Fprint(w, `{"Status":0,"Answer":[{"name":"auth.docker.io.","type":1,"data":"199.96.62.41"}]}`)
	}))
	defer poison.Close()

	oldProviders := dohProviders
	oldBudget := collectBudget
	defer func() {
		dohProviders = oldProviders
		collectBudget = oldBudget
	}()
	dohProviders = []dohProvider{{"poison", "alidns", poison.URL}}
	collectBudget = 400 * time.Millisecond

	cands, err := CollectContext(context.Background(), "auth.docker.io")
	if err != nil {
		t.Fatalf("CollectContext: %v", err)
	}
	got := map[string]string{}
	for _, c := range cands {
		got[c.IP] = c.Source
	}
	if got["104.18.43.178"] != "seed" {
		t.Errorf("缺少内置种子候选: %v", cands)
	}
	if _, ok := got["34.226.69.105"]; ok {
		t.Errorf("auth.docker.io 不应混入 registry-1 的 AWS 种子: %v", cands)
	}
	if _, ok := got["199.96.62.41"]; !ok {
		t.Errorf("DoH 返回的候选应保留(交由 TLS 校验过滤): %v", cands)
	}
}

// TestDockerHubSeedsAreDomainSpecific 校验 Docker Hub 5 个域名的种子
// 只包含各自真实解析出的地址,不把一个域名的 IP 混入另一个域名。
func TestDockerHubSeedsAreDomainSpecific(t *testing.T) {
	cases := map[string]struct {
		domain string
		want   []string
		forbid []string
	}{
		"registry": {"registry-1.docker.io", []string{"3.216.164.230", "32.201.170.13"}, []string{"104.18.43.178"}},
		"auth":     {"auth.docker.io", []string{"104.18.43.178", "172.64.144.78"}, []string{"34.226.69.105", "3.216.164.230"}},
		"blob-cdn": {"production.cloudflare.docker.com", []string{"104.16.97.215", "104.16.101.215"}, []string{"104.18.43.178"}},
		"portal":   {"docker.io", []string{"54.146.190.197", "98.80.22.4", "35.170.132.127"}, []string{"104.18.43.178"}},
		"hub":      {"hub.docker.com", []string{"104.18.43.187", "172.64.144.69"}, []string{"44.219.3.189"}},
	}
	for name, tc := range cases {
		seeds := map[string]bool{}
		for _, ip := range builtinSeeds[tc.domain] {
			seeds[ip] = true
		}
		for _, ip := range tc.want {
			if !seeds[ip] {
				t.Errorf("%s: %s 缺少种子 %s", name, tc.domain, ip)
			}
		}
		for _, ip := range tc.forbid {
			if seeds[ip] {
				t.Errorf("%s: %s 不应包含种子 %s", name, tc.domain, ip)
			}
		}
	}
}

// TestCollectEarlyReturnNeedsDNSPod 验证仅 AliDNS 应答不会触发早返回,
// 必须等到 DNSPod 应答后才提前结束,避免污染结果抢先截断真实解析。
func TestCollectEarlyReturnNeedsDNSPod(t *testing.T) {
	fast := func(ip string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/dns-json")
			fmt.Fprintf(w, `{"Status":0,"Answer":[{"name":"example.test.","type":1,"data":%q}]}`, ip)
		}))
	}
	a1 := fast("199.96.62.41")
	defer a1.Close()
	a2 := fast("31.13.84.34")
	defer a2.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer slow.Close()

	oldProviders := dohProviders
	oldBudget, oldGrace := collectBudget, collectGrace
	defer func() {
		dohProviders = oldProviders
		collectBudget, collectGrace = oldBudget, oldGrace
	}()
	dohProviders = []dohProvider{
		{"a1", "alidns", a1.URL},
		{"a2", "alidns", a2.URL},
		{"slow", "cloudflare", slow.URL},
	}
	collectBudget = 300 * time.Millisecond
	collectGrace = 50 * time.Millisecond

	start := time.Now()
	if _, err := CollectContext(context.Background(), "example.test"); err != nil {
		t.Fatalf("CollectContext: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Errorf("仅 AliDNS 应答不应早返回,实际耗时 %v", elapsed)
	}
}
