//go:build windows

package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"accelhub/internal/hosts"
	"golang.org/x/sys/windows"
)

// isAdmin 检查当前进程是否属于 Administrators 组(供界面展示权限状态)。
func isAdmin() bool {
	// S-1-5-32-544 二进制形式:revision=1, count=2, authority=5, subauth=[32,544]
	sid := []byte{
		0x01, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x05,
		0x20, 0x00, 0x00, 0x00, 0x22, 0x02, 0x00, 0x00,
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	var member bool
	ret, _, _ := syscall.Syscall(procCheckTokenMembership.Addr(), 3,
		uintptr(unsafe.Pointer(&token)),
		uintptr(unsafe.Pointer(&sid[0])),
		uintptr(unsafe.Pointer(&member)),
	)
	return ret != 0 && member
}

var (
	modAdvAPI32            = syscall.NewLazyDLL("advapi32.dll")
	procCheckTokenMembership = modAdvAPI32.NewProc("CheckTokenMembership")
	modShell32              = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW       = modShell32.NewProc("ShellExecuteW")
)

// writeHostsElevated 写 hosts:先直写;仅权限不足时经 UAC 提权重试。
func writeHostsElevated(path string, entries map[string]string) error {
	if err := hosts.Write(path, entries); err == nil || !isAccessDenied(err) {
		return err // 成功,或失败原因与权限无关
	}
	return elevateHostsOp("write", path, entries)
}

// removeHostsElevated 还原 hosts:先直还原;仅权限不足时经 UAC 提权。
func removeHostsElevated(path string) error {
	if err := hosts.Remove(path); err == nil || !isAccessDenied(err) {
		return err
	}
	return elevateHostsOp("remove", path, nil)
}

// isAccessDenied 判断错误是否为 Windows 权限拒绝。
func isAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Access is denied") || strings.Contains(msg, "denied") ||
		strings.Contains(msg, "权限")
}

// elevateHostsOp 以管理员权限运行自身的一个副本执行 hosts 操作。
// 协议:payload JSON 文件 {op,path,entries,result};子进程填 result 后退出,
// 父进程轮询读取(最长 60s),实现"一次 UAC 授权完成一次写操作"。
func elevateHostsOp(op, path string, entries map[string]string) error {
	payload := map[string]any{"op": op, "path": path, "entries": entries, "result": ""}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "accelhub-elev-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	exePtr, _ := syscall.UTF16PtrFromString(exe)
	argsPtr, _ := syscall.UTF16PtrFromString(fmt.Sprintf(`-elevated-worker "%s"`, tmp.Name()))
	verbP := unsafe.Pointer(verb)
	exeP := unsafe.Pointer(exePtr)
	argsP := unsafe.Pointer(argsPtr)
	cwd, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	sw := int32(1) // SW_SHOWNORMAL
	ret, _, _ := procShellExecuteW.Call(
		0, uintptr(verbP), uintptr(exeP), uintptr(argsP), uintptr(unsafe.Pointer(cwd)), uintptr(sw),
	)
	if ret <= 32 {
		return fmt.Errorf("UAC 提权被拒绝或失败(代码 %d)", ret)
	}

	// 轮询子进程写回 result(最长 60s)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
		raw, err := os.ReadFile(tmp.Name())
		if err != nil {
			continue
		}
		var out struct {
			Result string `json:"result"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(raw, &out) == nil && out.Result != "" {
			if out.Error != "" {
				return fmt.Errorf("提权写 hosts 失败: %s", out.Error)
			}
			return nil
		}
	}
	return fmt.Errorf("提权写 hosts 超时")
}
