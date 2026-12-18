package assets

// gm_page.go —— GM 控制台单页（embed/gm/index.html）页面读取。
// 页面字节由本包内嵌（GmIndexHTML），运行期不读磁盘。开发期
// 可用 -gmdev 指定磁盘路径热改页面，读取失败回落内嵌版本。

import (
	"log"
	"os"
)

// devGmHTMLPath 是开发期从磁盘读页面的路径（-gmdev 注入）。空 = 用内嵌版本。
var devGmHTMLPath string

// SetGmDevHTMLPath 由 main 在解析 -gmdev 后调用；空串表示回落内嵌版本。
func SetGmDevHTMLPath(p string) { devGmHTMLPath = p }

// GmPageHTML 返回 GM 页面内容：开发期路径有效则读磁盘，否则用内嵌版本。
func GmPageHTML() []byte {
	if devGmHTMLPath != "" {
		if b, err := os.ReadFile(devGmHTMLPath); err == nil {
			return b
		} else {
			log.Printf("gmhttp: 读开发期页面 %s 失败，回落内嵌版本: %v", devGmHTMLPath, err)
		}
	}
	return GmIndexHTML
}
