// Package hosts 管理系统 hosts 文件中的 AccelHub 标记块。
//
// 规范:
//   - 标记块以固定注释边界包裹,只管理块内内容,绝不触碰其他行;
//   - 首次写入前备份原文件为 hosts.bak-<时间戳>;
//   - 写入走"读全文 → 删旧块 → 追加新块 → 临时文件 → 原子 rename";
//   - 还原 = 删块 + 写回备份内容;备份缺失时仅删块,不破坏用户内容。
package hosts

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

// Write 以原子方式把映射写入标记块。
func Write(path string, entries map[string]string) error {
	// TODO(M1): 实现备份 + 原子写入 + 失败回滚。
	return nil
}

// Remove 删除标记块并还原备份内容。
func Remove(path string) error {
	// TODO(M1): 实现还原逻辑。
	return nil
}
