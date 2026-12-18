package fs2server

// newbie_snake_spawn_internal_test.go —— 诊断 M006 抓蛇环动态 NPC 是否推包。

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// TestNewbieSnakeSpawnPackets stage=6 step=0 时 newbieSpawnScene 应推 3 条蛇的四件套。
func TestNewbieSnakeSpawnPackets(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 6
	st.NewbieStep = 0
	st.NewbieCount = 0
	st.NewbieKillMask = 0
	st.SceneID = 1001
	st.PosX, st.PosY = 48, 138

	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.newbie().newbieSpawnScene(sess, st)

	// 收集输出帧：pid16(AddNPC) 且实体 id 在 310001..310003
	found := 0
	for i := 0; i < 128; i++ {
		var raw []byte
		select {
		case b := <-ch:
			raw = b
		default:
			i = 128
			break
		}
		if raw == nil {
			continue
		}
		rest := raw
		for len(rest) >= 4 {
			pid := binary.LittleEndian.Uint32(rest)
			// 每帧定长未知，逐帧扫描 pid16
			if pid == 16 && len(rest) >= 12 {
				id := int32(binary.LittleEndian.Uint32(rest[4:]))
				if id >= 310001 && id <= 310003 {
					found++
					t.Logf("发现蛇 AddNPC id=%d", id)
				}
			}
			rest = rest[4:] // 无法可靠分帧，整体滑动搜索
		}
	}
	if found < 3 {
		t.Fatalf("stage6 spawn 应推 3 条蛇 AddNPC(310001-3)，实得 %d（滑动扫描）", found)
	}
}

// TestNewbieSnakeSpawnAfterTravel M005 travel（村西 47,137，JSON 配置）到达
// → advance 到 M006 推蛇；模拟客户端过场丢包后，第一次移动上报应补推。
func TestNewbieSnakeSpawnAfterTravel(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 5
	st.NewbieStep = 2 // travel：JSON 配置目标是村西 (47,137)
	st.SceneID = 1001
	st.PosX, st.PosY = 47, 137

	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.newbie().NewbieOnMove(st, sess)

	if st.NewbieStage != 6 {
		t.Fatalf("travel 到达应推进到 M006，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
	if sess.newbieSpawnConfirm {
		t.Fatal("跨环推进的推蛇不应自带确认（应留待移动上报确认）")
	}

	// 模拟过场丢包：排空当前输出，然后一次移动上报应补推 3 条蛇。
	for {
		select {
		case <-ch:
			continue
		default:
		}
		break
	}
	st.PosX, st.PosY = 48, 138
	srv.newbie().NewbieOnMove(st, sess)
	if !sess.newbieSpawnConfirm {
		t.Fatal("移动上报后应置确认标记")
	}
	found := 0
	for {
		var raw []byte
		select {
		case b := <-ch:
			raw = b
		default:
			goto done
		}
		if bytes.Contains(raw, le32bytes(16)) && (bytes.Contains(raw, le32bytes(310001)) ||
			bytes.Contains(raw, le32bytes(310002)) || bytes.Contains(raw, le32bytes(310003))) {
			found++
		}
	}
done:
	if found < 1 {
		t.Fatal("移动上报应补推蛇 AddNPC 帧")
	}
}

// TestNewbieSnakeSpawnMaskHeal count=0 但击杀位图脏（重置漏清遗留）→
// spawnScene 应自愈清零并正常推蛇。
func TestNewbieSnakeSpawnMaskHeal(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 6
	st.NewbieStep = 0
	st.NewbieCount = 0
	st.NewbieKillMask = 0b111 // 脏状态：上一轮打死的 3 条蛇位图没被重置清掉
	st.SceneID = 1001
	st.PosX, st.PosY = 48, 138

	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.newbie().newbieSpawnScene(sess, st)

	if st.NewbieKillMask != 0 {
		t.Fatalf("count=0 的脏位图应被自愈清零，实得 %d", st.NewbieKillMask)
	}
	found := 0
	for {
		var raw []byte
		select {
		case b := <-ch:
			raw = b
		default:
			goto done
		}
		if bytes.Contains(raw, le32bytes(16)) && (bytes.Contains(raw, le32bytes(310001)) ||
			bytes.Contains(raw, le32bytes(310002)) || bytes.Contains(raw, le32bytes(310003))) {
			found++
		}
	}
done:
	if found < 3 {
		t.Fatalf("自愈后应推 3 条蛇 AddNPC，实得 %d", found)
	}
}

func le32bytes(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}
