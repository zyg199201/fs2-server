package main

import (
	"fmt"
	"os"
	"path/filepath"

	"fs2server/internal/questgen"
)

// mustEmit 生成主线分片（失败直接退出）。
func mustEmit(nodes []questgen.Node, pool []questgen.NPCRef, base map[string]questgen.QuestOut) map[string][]byte {
	shards, err := questgen.Emit(nodes, questgen.EmitOptions{Pool: pool, Base: base})
	if err != nil {
		fail("生成分片: %v", err)
	}
	return shards
}

// writeShards 把分片写到目录。
func writeShards(outDir string, shards map[string][]byte) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fail("建输出目录: %v", err)
	}
	for name, data := range shards {
		path := filepath.Join(outDir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			fail("写 %s: %v", name, err)
		}
		fmt.Printf("wrote %s (%d bytes)\n", path, len(data))
	}
}
