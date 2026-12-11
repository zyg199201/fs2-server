package fs2server

import (
	_ "embed"
	"log"
	"os"
)

// embed_gm.go —— GM 控制台单页（embed/gm/index.html）内嵌。
// 运行期不读磁盘，随二进制分发；//go:embed 不能写在嵌套目录，故锚定在包根。
//
//go:embed embed/gm/index.html
var gmIndexHTML []byte

// devGmHTMLPath 是开发期从磁盘读页面的路径（-gmdev 注入）。空 = 用内嵌版本。
// 存在的意义：改一行 CSS 不必重编 40MB 二进制并重启（重启会踢掉在线客户端）。
var devGmHTMLPath string

// SetGmDevHTMLPath 由 main 在解析 -gmdev 后调用；空串表示回落内嵌版本。
func SetGmDevHTMLPath(p string) {
	devGmHTMLPath = p
}

// gmPageHTML 返回 GM 页面内容：开发期路径有效则读磁盘，否则用内嵌版本。
func gmPageHTML() []byte {
	if devGmHTMLPath != "" {
		if b, err := os.ReadFile(devGmHTMLPath); err == nil {
			return b
		} else {
			log.Printf("gmhttp: 读开发期页面 %s 失败，回落内嵌版本: %v", devGmHTMLPath, err)
		}
	}
	return gmIndexHTML
}
