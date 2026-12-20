// Package api 提供 Web 管理界面的 HTTP API,仅绑定 127.0.0.1。
//
// 远程访问需经 fnOS 安全入口转发并启用 Token 鉴权。
package api

// Server 管理界面服务。
type Server struct {
	Addr string // 默认 127.0.0.1:8787
}

// New 创建服务并注册路由。
func New() *Server {
	// TODO(M2): 注册总览/域名明细/开关/刷新/日志等 API,go:embed ui/。
	return &Server{Addr: "127.0.0.1:8787"}
}

// Start 阻塞启动 HTTP 服务。
func (s *Server) Start() error {
	// TODO(M2): 实现。
	return nil
}
