package api

import (
	"os"
	"runtime"
)

// inContainer 判断当前是否运行在容器中。
// 官方镜像通过 ENV ACCELHUB_DOCKER=1 显式标记;同时兼容 Docker 默认创建的 /.dockerenv。
func inContainer() bool {
	if os.Getenv("ACCELHUB_DOCKER") == "1" {
		return true
	}
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/.dockerenv"); err == nil {
			return true
		}
	}
	return false
}
