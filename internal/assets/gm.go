package assets

import _ "embed"

// GmIndexHTML 是 GM 控制台单页（embed/gm/index.html）内嵌字节。
// 由 gm 包读取后按开发期路径或内嵌版本返回给 HTTP 处理。
//
//go:embed embed/gm/index.html
var GmIndexHTML []byte
