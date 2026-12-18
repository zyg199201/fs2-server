package fs2server

// npc_singledir_internal_test.go —— 单朝向静态模型 NPC（西岐告示牌 31125）
// 的 add_npc(16) dir 字段回归守卫。
//
// 31125 的 stand.fsi.cfg 只有 3 个逻辑帧（1 方向），普通 NPC 是 10 方向×3 帧。
// 客户端按 dir 取帧，dir≠0 越界 → 模型不画、只剩名字，玩家看到「没有实体、点不到」。

import (
	"encoding/binary"
	"fs2server/internal/config"
	"testing"
	"time"
)

func TestSingleDirIcons(t *testing.T) {
	if !IsSingleDirIcon(31125) {
		t.Fatal("西岐告示牌 icon=31125 应标记为单朝向静态模型")
	}
	if !IsSingleDirIcon(44010) {
		t.Fatal("家族守护金桔 icon=44010 应标记为单朝向静态模型")
	}
	for _, ic := range []int32{31086, 53013, 32050, 51001} {
		if !IsSingleDirIcon(ic) {
			t.Fatalf("单朝向静态模型 icon=%d 应标记为单朝向", ic)
		}
	}
	if IsSingleDirIcon(31005) {
		t.Fatal("普通 10 方向 NPC 模型（姬发 31005）不应被当成单朝向")
	}
}

// parseAddNPCDir 从 pid=16 帧里解出 (id, icon, dir)。
func parseAddNPCDir(p []byte) (id, icon, dir int32, ok bool) {
	if payloadPID(p) != 16 || len(p) < 20 {
		return 0, 0, 0, false
	}
	off := 4
	id = int32(binary.LittleEndian.Uint32(p[off:]))
	icon = int32(binary.LittleEndian.Uint32(p[off+4:]))
	off += 12 // id + icon + packPos
	skipStr := func() bool {
		if off+4 > len(p) {
			return false
		}
		n := int(binary.LittleEndian.Uint32(p[off:]))
		off += 4 + n
		return off <= len(p)
	}
	if !skipStr() || !skipStr() || !skipStr() { // name, title, addon
		return 0, 0, 0, false
	}
	if off+12 > len(p) {
		return 0, 0, 0, false
	}
	dir = int32(binary.LittleEndian.Uint32(p[off:]))
	return id, icon, dir, true
}

func TestPushSceneNPCsSingleDirIconGetsDirZero(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	st := &PlayerState{UID: 63101, Name: "单朝向测试", Icon: 10001, Level: 10}
	NormalizeQuest(st)
	st.SceneID, st.PosX, st.PosY = 1002, 600, 200
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 63101, State: st}

	srv.NPC().pushSceneNPCsImpl(sess, 1002)

	var (
		boardDir   = int32(-1)
		normalDir  = int32(-1)
		normalIcon int32
	)
	for _, p := range drainFrames(ch, 150*time.Millisecond) {
		id, icon, dir, ok := parseAddNPCDir(p)
		if !ok {
			continue
		}
		if id == 321 {
			boardDir = dir
			if icon != 31125 {
				t.Fatalf("西岐告示牌(321) 的 icon=%d，期望 31125", icon)
			}
		} else if normalDir < 0 && !IsSingleDirIcon(icon) {
			normalDir, normalIcon = dir, icon
		}
	}
	if boardDir != 0 {
		t.Fatalf("西岐告示牌(321/31125) add_npc 的 dir=%d，单朝向模型必须为 0（否则取帧越界不显示）", boardDir)
	}
	if normalDir != NpcDefaultDir {
		t.Fatalf("普通 NPC(icon=%d) dir=%d，期望默认正面朝向 %d", normalIcon, normalDir, NpcDefaultDir)
	}
}
