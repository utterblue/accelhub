// Package log 提供本地分级日志:内存环形缓冲 + 可选文件落盘。
// 默认不对外上报,仅 Web 界面可查看最近日志。
package log

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Level 日志级别。
type Level int

const (
	Info Level = iota
	OK
	Warn
	Err
)

func (l Level) String() string {
	switch l {
	case OK:
		return "OK"
	case Warn:
		return "WARN"
	case Err:
		return "ERR"
	default:
		return "INFO"
	}
}

// Logger 线程安全的本地日志器。
type Logger struct {
	mu        sync.Mutex
	lines     []string
	max       int
	file      *os.File
	enableFile bool
}

// New 创建日志器,ring 为内存保留行数;filePath 非空时同时落盘。
func New(ring int, filePath string) (*Logger, error) {
	l := &Logger{max: ring, lines: make([]string, 0, ring)}
	if filePath != "" {
		f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, fmt.Errorf("open log file: %w", err)
		}
		l.file = f
		l.enableFile = true
	}
	return l, nil
}

// logf 记录一条日志(内部实现)。
func (l *Logger) logf(level Level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[%s] %-4s %s", time.Now().Format("15:04:05"), level, msg)

	l.mu.Lock()
	l.lines = append(l.lines, line)
	if len(l.lines) > l.max {
		l.lines = l.lines[len(l.lines)-l.max:]
	}
	f := l.file
	l.mu.Unlock()

	if f != nil {
		fmt.Fprintln(f, line) //nolint:errcheck
	}
}

// Infof 记录 INFO 级日志。
func (l *Logger) Infof(format string, args ...any) { l.logf(Info, format, args...) }

// OKf 记录成功日志。
func (l *Logger) OKf(format string, args ...any) { l.logf(OK, format, args...) }

// Warnf 记录警告日志。
func (l *Logger) Warnf(format string, args ...any) { l.logf(Warn, format, args...) }

// Errf 记录错误日志。
func (l *Logger) Errf(format string, args ...any) { l.logf(Err, format, args...) }

// Lines 返回最近 n 行日志(最新在末尾)。
func (l *Logger) Lines(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.lines) {
		n = len(l.lines)
	}
	out := make([]string, n)
	copy(out, l.lines[len(l.lines)-n:])
	return out
}
