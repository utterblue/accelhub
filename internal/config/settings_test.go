package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveAndLoadAddr(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AccelHub", "settings.json")
	if got := LoadSavedAddr(path); got != "" {
		t.Fatalf("缺失文件时应返回空,得到 %q", got)
	}
	if err := SaveAddr(path, "127.0.0.1:18888"); err != nil {
		t.Fatal(err)
	}
	if got := LoadSavedAddr(path); got != "127.0.0.1:18888" {
		t.Fatalf("LoadSavedAddr = %q", got)
	}
	if err := os.WriteFile(path, []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LoadSavedAddr(path); got != "" {
		t.Fatalf("非法内容应返回空,得到 %q", got)
	}
}
