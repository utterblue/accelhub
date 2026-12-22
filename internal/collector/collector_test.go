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
		{"0.0.0.0", false},      // 未指定
		{"::1", false},          // IPv6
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
		{"fast-1", s1.URL},
		{"fast-2", s2.URL},
		{"slow", slow.URL},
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
