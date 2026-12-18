package assets

import (
	"embed"
	"io/fs"
)

//go:embed all:embed
var EmbedAll embed.FS

// EmbeddedFS 供 proto 包通过依赖注入访问内嵌素材。
func EmbeddedFS() fs.FS { return EmbedAll }
