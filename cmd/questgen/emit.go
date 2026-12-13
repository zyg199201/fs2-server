package main

import (
	"fmt"
	"os"
	"path/filepath"

	"fs2server/questgen"
)

// emitTo 生成并写出分片。
func emitTo(outDir string, nodes []questgen.Node, pool []questgen.NPCRef, base map[string]questgen.QuestOut) {
	shards, err := questgen.Emit(nodes, questgen.EmitOptions{Pool: pool, Base: base})
	if err != nil {
		fail("生成分片: %v", err)
	}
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
