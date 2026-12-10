package fs2server

import _ "embed"

// embed_gm.go —— GM 控制台单页（embed/gm/index.html）内嵌。
// 运行期不读磁盘，随二进制分发；//go:embed 不能写在嵌套目录，故锚定在包根。
//
//go:embed embed/gm/index.html
var gmIndexHTML []byte
