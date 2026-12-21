// Package config 加载域名清单(domains.yaml)与运行设置。
//
// 域名清单外置于配置文件,便于增删域名而不改动代码;
// 单文件分发时由 assets 包的内嵌副本兜底,无需任何外部配置。
package config

import (
	"fmt"
	"os"

	"accelhub/assets"

	"gopkg.in/yaml.v3"
)

// Site 一个加速站点(GitHub / Docker Hub)。
type Site struct {
	Name    string   `yaml:"name"`
	Enabled bool     `yaml:"enabled"`
	Domains []Domain `yaml:"domains"`
}

// Domain 单个加速域名。
type Domain struct {
	Name    string `yaml:"name"`
	Purpose string `yaml:"purpose"`
}

// Load 解析域名清单:优先读 path 文件,不存在时回退到内嵌副本
// (单文件分发的 accelhub.exe 无需外部配置即可运行)。
func Load(path string) ([]Site, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		data = assets.EmbeddedDomains
	}
	var doc struct {
		Sites []Site `yaml:"sites"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse domains config: %w", err)
	}
	if len(doc.Sites) == 0 {
		return nil, fmt.Errorf("%s: no sites defined", path)
	}
	for i, s := range doc.Sites {
		if s.Name == "" {
			return nil, fmt.Errorf("%s: site #%d missing name", path, i)
		}
		if len(s.Domains) == 0 {
			return nil, fmt.Errorf("%s: site %s has no domains", path, s.Name)
		}
		seen := map[string]bool{}
		for _, d := range s.Domains {
			if d.Name == "" {
				return nil, fmt.Errorf("%s: site %s has domain with empty name", path, s.Name)
			}
			if seen[d.Name] {
				return nil, fmt.Errorf("%s: site %s duplicates domain %s", path, s.Name, d.Name)
			}
			seen[d.Name] = true
		}
	}
	return doc.Sites, nil
}

// EnabledDomains 返回指定站点启用的域名列表。
func EnabledDomains(s Site) []Domain {
	if !s.Enabled {
		return nil
	}
	return s.Domains
}
