// Package ui 内嵌 Web 界面静态资源(go:embed)。
// 放在 ui 目录内,使 embed 路径合法(embed 不可越出所在目录)。
package ui

import _ "embed"

//go:embed index.html
var IndexHTML []byte
