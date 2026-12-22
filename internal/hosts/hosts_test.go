package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const userHosts = `# 用户的自定义内容
127.0.0.1 localhost
::1 localhost ip6-localhost

# 另一条自定义
192.168.1.1 myrouter
`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWriteCreatesBlock(t *testing.T) {
	path := writeTemp(t, userHosts)
	entries := map[string]string{
		"github.com":                  "140.82.121.4",
		"registry-1.docker.io":        "52.58.224.100",
	}
	if err := Write(path, entries); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)

	// 用户原有内容原样保留
	for _, line := range strings.Split(userHosts, "\n") {
		if line != "" && !strings.Contains(s, line) {
			t.Errorf("用户内容丢失: %q", line)
		}
	}
	// 标记块与条目存在
	if !strings.Contains(s, BeginMarker) || !strings.Contains(s, EndMarker) {
		t.Error("标记块边界缺失")
	}
	for d, ip := range entries {
		if !strings.Contains(s, ip+" "+d) {
			t.Errorf("条目缺失: %s %s", ip, d)
		}
	}
	// 首次写入生成了备份
	matches, _ := filepath.Glob(path + ".bak-*")
	if len(matches) == 0 {
		t.Error("未生成备份")
	}
}

func TestWriteIdempotent(t *testing.T) {
	path := writeTemp(t, userHosts)
	entries := map[string]string{"github.com": "140.82.121.4"}
	if err := Write(path, entries); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	// 再次写入(不同 IP)不应产生第二个块,也不应新增备份
	if err := Write(path, map[string]string{"github.com": "140.82.121.9"}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if strings.Count(string(after), BeginMarker) != 1 {
		t.Error("重复写入产生多个标记块")
	}
	if !strings.Contains(string(after), "140.82.121.9 github.com") {
		t.Error("更新未生效")
	}
	_ = before
	matches, _ := filepath.Glob(path + ".bak-*")
	if len(matches) != 1 {
		t.Errorf("重复写入新增了备份: %d", len(matches))
	}
}

func TestRemoveRestoresBackup(t *testing.T) {
	path := writeTemp(t, userHosts)
	entries := map[string]string{"github.com": "140.82.121.4"}
	if err := Write(path, entries); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != userHosts {
		t.Errorf("还原内容不一致:\n got: %q\nwant: %q", string(got), userHosts)
	}
	// 备份文件已清理
	if matches, _ := filepath.Glob(path + ".bak-*"); len(matches) != 0 {
		t.Errorf("备份未清理: %v", matches)
	}
}

func TestRemoveWithoutBackup(t *testing.T) {
	// 手工构造一个无备份的块,删除时只删块、不破坏其他内容
	path := writeTemp(t, userHosts+"\n"+BeginMarker+"\n1.2.3.4 example.com\n"+EndMarker+"\n")
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if strings.Contains(string(got), "example.com") {
		t.Error("无备份还原时条目未删除")
	}
	for _, line := range strings.Split(userHosts, "\n") {
		if line != "" && !strings.Contains(string(got), line) {
			t.Errorf("用户内容丢失: %q", line)
		}
	}
}

func TestParseBlock(t *testing.T) {
	path := writeTemp(t, userHosts+"\n"+BeginMarker+"\n1.2.3.4 example.com\n5.6.7.8 other.test\n"+EndMarker+"\n")
	entries, err := ParseBlock(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("解析条目数 = %d", len(entries))
	}
	if entries["example.com"] != "1.2.3.4" || entries["other.test"] != "5.6.7.8" {
		t.Errorf("解析结果错误: %v", entries)
	}
}

func TestRemoveWithoutBlockKeepsContent(t *testing.T) {
	path := writeTemp(t, userHosts)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != userHosts {
		t.Errorf("无标记块时 Remove 改动了 hosts:/n got: %q\nwant: %q", string(got), userHosts)
	}
	after, _ := os.Stat(path)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("无标记块时 Remove 不应重写文件(mtime 变化)")
	}
	if matches, _ := filepath.Glob(path + ".bak-*"); len(matches) != 0 {
		t.Errorf("无标记块时不应产生备份: %v", matches)
	}
}
