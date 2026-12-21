package config

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Settings 持久化的用户设置(管理界面监听地址等)。
type Settings struct {
	Addr string `json:"addr,omitempty"`
}

// DefaultSettingsPath 返回用户设置文件路径(%AppData%\AccelHub\settings.json;
// 取不到用户配置目录时回退到可执行文件同目录)。
func DefaultSettingsPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "AccelHub", "settings.json")
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "accelhub-settings.json")
	}
	return "accelhub-settings.json"
}

// LoadSavedAddr 读取已保存的管理界面监听地址;文件缺失或内容非法时返回 ""。
func LoadSavedAddr(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var st Settings
	if json.Unmarshal(data, &st) != nil {
		return ""
	}
	addr := strings.TrimSpace(st.Addr)
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return addr
}

// SaveAddr 原子写入管理界面监听地址。
func SaveAddr(path, addr string) error {
	if path == "" {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(Settings{Addr: addr}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
