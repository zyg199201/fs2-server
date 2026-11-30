package fs2server

import (
	"embed"
	"io/fs"
)

//go:embed all:embed
var embedAll embed.FS

// EmbeddedFS 供 proto 包通过依赖注入访问内嵌素材。
func EmbeddedFS() fs.FS { return embedAll }
