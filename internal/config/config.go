// Package config 加载域名清单(domains.yaml)与运行设置。
//
// 域名清单外置于配置文件,便于增删域名而不改动代码。
package config

// Site 一个加速站点(GitHub / Docker Hub)。
type Site struct {
	Name    string   `yaml:"-"`
	Enabled bool     `yaml:"enabled"`
	Domains []Domain `yaml:"domains"`
}

// Domain 单个加速域名。
type Domain struct {
	Name    string `yaml:"name"`
	Purpose string `yaml:"purpose"`
}

// Load 解析域名清单文件。
func Load(path string) ([]Site, error) {
	// TODO(M1): 实现 YAML 解析与校验。
	return nil, nil
}
