// Package hosts 管理系统 hosts 文件中的 AccelHub 标记块。
//
// 规范:
//   - 标记块以固定注释边界包裹,只管理块内内容,绝不触碰其他行;
//   - 首次写入前备份原文件为 hosts.bak-<时间戳>;
//   - 写入走"读全文 → 删旧块 → 追加新块 → 临时文件 → 原子 rename";
//   - 还原 = 删块 + 写回备份内容;备份缺失时仅删块,不破坏用户内容。
package hosts

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	// BeginMarker / EndMarker 是标记块边界,幂等增删的依据。
	BeginMarker = "# >>> accelhub BEGIN (managed, do not edit) >>>"
	EndMarker   = "# <<< accelhub END <<<"
)

// Paths 两个平台上的 hosts 文件路径。
var Paths = map[string]string{
	"windows": `C:\Windows\System32\drivers\etc\hosts`,
	"linux":   "/etc/hosts",
}

// DefaultPath 按当前系统返回默认 hosts 路径。
func DefaultPath() string {
	return Paths[runtime.GOOS]
}

// hasBlock 判断内容中是否含标记块。
func hasBlock(content string) bool {
	return strings.Contains(content, BeginMarker) && strings.Contains(content, EndMarker)
}

// stripBlock 删除标记块(含边界行)并规整尾部换行。
func stripBlock(content string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	inside := false
	for _, ln := range lines {
		if strings.TrimSpace(ln) == BeginMarker {
			inside = true
			continue
		}
		if strings.TrimSpace(ln) == EndMarker {
			inside = false
			continue
		}
		if !inside {
			out = append(out, ln)
		}
	}
	res := strings.Join(out, "\n")
	res = strings.TrimRight(res, "\n")
	return res
}

// blockLines 生成标记块内容行。
func blockLines(entries map[string]string) []string {
	domains := make([]string, 0, len(entries))
	for d := range entries {
		domains = append(domains, d)
	}
	sort.Strings(domains)
	lines := []string{BeginMarker, "# AccelHub accelerated entries - auto-generated, do not edit"}
	for _, d := range domains {
		lines = append(lines, fmt.Sprintf("%s %s", entries[d], d))
	}
	lines = append(lines, EndMarker)
	return lines
}

// Write 以原子方式把映射写入标记块;首次写入前备份原文件。
func Write(path string, entries map[string]string) error {
	orig, err := os.ReadFile(path)
	backupMade := false
	switch {
	case err == nil:
		if !hasBlock(string(orig)) {
			bak := fmt.Sprintf("%s.bak-%s", path, time.Now().Format("20060102-150405"))
			if err := os.WriteFile(bak, orig, 0o644); err != nil {
				return fmt.Errorf("backup hosts: %w", err)
			}
			backupMade = true
		}
	case os.IsNotExist(err):
		// hosts 不存在:直接创建,无需备份
	default:
		return fmt.Errorf("read hosts: %w", err)
	}

	content := ""
	if err == nil {
		content = string(orig)
	}
	newContent := renderWithBlock(content, entries)

	if err := writeFileAtomic(path, []byte(newContent)); err != nil {
		return err
	}
	_ = backupMade
	return nil
}

// writeFileAtomic 写入文件:优先"临时文件 + rename"原子写;
// rename 失败(如 Docker 单文件绑定挂载的 /etc/hosts —— 内核 EBUSY
// 不允许 rename 覆盖挂载点)时回退为原地写入。绑定挂载的文件直接写
// 即可同步到宿主机,功能等价。
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".accelhub.tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write tmp: %w", err)
	}
	if err := os.Rename(tmp, path); err == nil {
		return nil
	}
	// rename 被拒:可能是绑定挂载(EBUSY),回退原地写入
	os.Remove(tmp) //nolint:errcheck
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("in-place write: %w", err)
	}
	return nil
}

// renderWithBlock 删除旧块并追加新块,保证唯一尾部换行。
func renderWithBlock(content string, entries map[string]string) string {
	base := stripBlock(content)
	block := strings.Join(blockLines(entries), "\n")
	if base == "" {
		return block + "\n"
	}
	return base + "\n\n" + block + "\n"
}

// Remove 删除标记块;若存在备份则写回备份内容并删除备份文件,
// 否则仅删除块本身(不破坏用户内容)。
func Remove(path string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read hosts: %w", err)
	}

	bak, bakErr := latestBackup(path)
	newContent := string(content)
	removed := hasBlock(string(content))
	if removed {
		newContent = stripBlock(string(content))
		if bakErr == nil {
			if b, err := os.ReadFile(bak); err == nil {
				newContent = string(b)
			}
			os.Remove(bak) //nolint:errcheck // 还原完成,不留残留
		}
		newContent = strings.TrimRight(newContent, "\n")
		if newContent != "" {
			newContent += "\n" // 保证唯一尾部换行
		}
	}

	if err := writeFileAtomic(path, []byte(newContent)); err != nil {
		return err
	}
	if !removed {
		return nil // 没有块,无需改动
	}
	return nil
}

// latestBackup 找最新的 hosts.bak-* 备份文件。
func latestBackup(path string) (string, error) {
	matches, err := filepath.Glob(path + ".bak-*")
	if err != nil || len(matches) == 0 {
		return "", fmt.Errorf("no backup")
	}
	best := matches[0]
	for _, m := range matches {
		if m > best {
			best = m
		}
	}
	return best, nil
}

// ParseBlock 解析 hosts 文件中标记块的"IP 域名"映射(供 status 展示)。
func ParseBlock(path string) (map[string]string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read hosts: %w", err)
	}
	out := map[string]string{}
	lines := strings.Split(string(content), "\n")
	inside := false
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == BeginMarker {
			inside = true
			continue
		}
		if t == EndMarker {
			inside = false
			continue
		}
		if !inside || t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		fields := strings.Fields(t)
		if len(fields) == 2 {
			out[fields[1]] = fields[0]
		}
	}
	return out, nil
}
