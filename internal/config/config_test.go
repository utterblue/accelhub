package config

import (
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	path := filepath.Join("..", "..", "assets", "domains.yaml")
	sites, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 2 {
		t.Fatalf("站点数 = %d, want 2", len(sites))
	}
	if sites[0].Name != "github" || sites[0].Enabled {
		t.Errorf("site[0] = %+v", sites[0])
	}
	if len(sites[0].Domains) != 14 {
		t.Errorf("github 域名数 = %d, want 14", len(sites[0].Domains))
	}
	if len(sites[1].Domains) != 5 {
		t.Errorf("dockerhub 域名数 = %d, want 5", len(sites[1].Domains))
	}
	names := map[string]bool{}
	for _, d := range sites[0].Domains {
		names[d.Name] = true
	}
	for _, want := range []string{
		"github.com", "api.github.com", "raw.githubusercontent.com",
		"objects.githubusercontent.com", "codeload.github.com",
		"github.githubassets.com", "central.github.com", "gist.github.com",
		"avatars.githubusercontent.com", "camo.githubusercontent.com",
		"user-images.githubusercontent.com", "private-user-images.githubusercontent.com",
		"media.githubusercontent.com", "release-assets.githubusercontent.com",
	} {
		if !names[want] {
			t.Errorf("缺少域名 %s", want)
		}
	}
}

func TestEnabledDomains(t *testing.T) {
	s := Site{Name: "x", Enabled: false, Domains: []Domain{{Name: "a.com"}}}
	if got := EnabledDomains(s); got != nil {
		t.Errorf("disabled 站点返回了 %v", got)
	}
	s.Enabled = true
	if got := EnabledDomains(s); len(got) != 1 || got[0].Name != "a.com" {
		t.Errorf("EnabledDomains = %v", got)
	}
}
