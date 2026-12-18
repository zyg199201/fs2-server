package fs2server

// newbie_track_link_internal_test.go —— 序章任务追踪 LookNpc 链接回归测试
//（2026-12-11 用户反馈「铁匠忠劝不能自动寻路」）。
//
// 根因：LookNpc 链接第 2 参（npc 引用 id）传 0。客户端 task_on_click_event →
// look_npc(ctx, npc_id, ...)：玩家离目标 <16 格时不寻路，直接对 npc_id 发
// rpc_server_click_sysnpc(pid780)/click_npc(pid36)。传 0 → 服务端丢弃 → 点击
// 静默无响应。修复：链接带原版 world NPC id（21..345），并实现 pid780 分发
// （>0 转发 HandleClickNPC 弹 326 菜单）。

import (
	"encoding/binary"
	"strconv"
	"strings"
	"testing"
	"time"
)

// collectTrackLines 从 captureSession 的帧流里取 pid=482 的 track_desc 行。
func collectTrackLines(t *testing.T, ch <-chan []byte) (desc []string, lines []string) {
	t.Helper()
	for {
		var frame []byte
		select {
		case frame = <-ch:
		case <-time.After(200 * time.Millisecond):
			return
		}
		if len(frame) < 4 {
			continue
		}
		pid := binary.LittleEndian.Uint32(frame)
		if pid != 482 {
			continue
		}
		pos := 4
		rdStr := func() string {
			n := int(binary.LittleEndian.Uint32(frame[pos:]))
			pos += 4
			s := string(frame[pos : pos+n])
			pos += n
			return s
		}
		rdStr()  // id
		pos += 4 // state
		desc = append(desc, rdStr())
		n := int(binary.LittleEndian.Uint32(frame[pos:]))
		pos += 4
		for i := 0; i < n; i++ {
			lines = append(lines, rdStr())
		}
		return
	}
}

// TestNewbieTrackLinkUsesWorldNPCID M009 追踪行的 LookNpc 链接必须携带
// 目标 NPC 的原版 world npc id（钦官=50 / 默风=54），否则近距点击静默失败。
func TestNewbieTrackLinkUsesWorldNPCID(t *testing.T) {
	for _, tc := range []struct {
		stage int32
		step  int32
		npcID int32
	}{
		{9, 0, 50}, // M009 step0 朝廷钦官
		{9, 1, 54}, // M009 step1 默风
	} {
		st := newEscortTestState(1)
		st.NewbieStage = tc.stage
		st.NewbieStep = tc.step
		st.SceneID = 1001

		srv := NewServer(nil)
		sess, ch := captureSession(t, srv)
		sess.actor = &PlayerActor{UID: st.UID, State: st}

		srv.newbie().newbieSendTask(sess, st, true)
		_, lines := collectTrackLines(t, ch)
		if len(lines) == 0 {
			t.Fatalf("stage=%d 未捕获 482 track 行", tc.stage)
		}
		want := "LookNpc"
		found := false
		for _, l := range lines {
			if strings.Contains(l, want) {
				// 链接参数应为 LookNpc,<npcID>,1001,...
				if !strings.Contains(l, sprintfLookNpc(tc.npcID)) {
					t.Fatalf("stage=%d step=%d 链接未带 npc id=%d：%q", tc.stage, tc.step, tc.npcID, l)
				}
				found = true
			}
		}
		if !found {
			t.Fatalf("stage=%d step=%d track 行里没有 LookNpc 链接：%v", tc.stage, tc.step, lines)
		}
	}
}

// sprintfLookNpc 构造期望的链接前缀（与 newbie_quest.go 的 Sprintf 对齐）。
func sprintfLookNpc(npcID int32) string {
	// 形如 #c(LookNpc,50,1001,218,115,newbie_jqM009)
	return "#c(LookNpc," + strconv.FormatInt(int64(npcID), 10) + ",1001,"
}
