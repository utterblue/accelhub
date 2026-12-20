// Package log 提供本地分级日志,默认不对外上报。
package log

// Level 日志级别。
type Level int

const (
	Info Level = iota
	OK
	Warn
	Err
)

// Logger 本地日志器。
type Logger struct{}

// New 创建日志器。
func New() *Logger { return &Logger{} }

// Infof 记录 INFO 级日志。
func (l *Logger) Infof(format string, args ...any) {}

// OKf 记录成功日志。
func (l *Logger) OKf(format string, args ...any) {}

// Warnf 记录警告日志。
func (l *Logger) Warnf(format string, args ...any) {}

// Errf 记录错误日志。
func (l *Logger) Errf(format string, args ...any) {}
