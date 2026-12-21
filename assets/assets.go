// Package assets 内嵌随二进制分发的静态资源。
// 放在仓库根目录,使 //go:embed 可直接引用 config/domains.yaml。
package assets

import _ "embed"

//go:embed domains.yaml
var EmbeddedDomains []byte
