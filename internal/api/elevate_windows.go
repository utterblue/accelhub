//go:build windows

package api

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"accelhub/internal/hosts"
	"golang.org/x/sys/windows"
)

// isAdmin 检查当前进程是否以管理员(已提权)身份运行,供界面展示权限状态。
func isAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// writeHostsElevated 写 hosts。程序启动时已整体提权,这里只做直接写入;
// 不再在运行期弹 UAC —— 权限不足时返回明确错误。
func writeHostsElevated(path string, entries map[string]string) error {
	if err := hosts.Write(path, entries); err != nil {
		if isAccessDenied(err) {
			return fmt.Errorf("写入 hosts 需要管理员权限,请以管理员身份重新启动 AccelHub: %w", err)
		}
		return err
	}
	return nil
}

// removeHostsElevated 还原 hosts。同 writeHostsElevated,不触发运行期 UAC。
func removeHostsElevated(path string) error {
	if err := hosts.Remove(path); err != nil {
		if isAccessDenied(err) {
			return fmt.Errorf("还原 hosts 需要管理员权限,请以管理员身份重新启动 AccelHub: %w", err)
		}
		return err
	}
	return nil
}

// isAccessDenied 判断错误是否为 Windows 权限拒绝。
func isAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return errors.Is(err, os.ErrPermission) ||
		strings.Contains(msg, "Access is denied") || strings.Contains(msg, "denied") ||
		strings.Contains(msg, "权限")
}
