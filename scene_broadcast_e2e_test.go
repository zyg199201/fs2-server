package fs2server

import (
	"encoding/binary"
	"fs2server/internal/config"
	"sync"
	"testing"
	"time"
)

// TestSceneEnterBroadcastServerE2E 是 S0-8 双开可见的 Server 级端到端复现。
//
// 两个方向都断言：
//  1. Enter 广播方向：A 先登录、B 后登录同场景，A 的下行应收到 B 的 290/17/82；
//  2. 进场补推方向：B 的下行应收到 A 的 290/17/82（pushScenePlayers）。
//
// 两个方向都走完整服务端登录路径（spawnActor + sendEnterGame），用两条真实
// net.Pipe 连接（captureSession），读的是 wireConn 编码后的下行 payload。
//
// 真机曾出现"后登录者看不到先登录者"（即补推方向失效）；本用例用于把服务端
// 该方向钉死：PASS=服务端确实把 A 的帧发到了 B 的连接，问题在客户端渲染。
func TestSceneEnterBroadcastServerE2E(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	srv.World = NewWorld()
	srv.DisableNPCPush = true // 避免 NPC 帧淹没连接

	sessA, chA := captureSession(t, srv)
	sessB, chB := captureSession(t, srv)

	type frame struct {
		pid uint32
		uid int32 // 帧内第一个 int（add_player/player_detail 的 id）；短帧记 -1
	}
	var mu sync.Mutex
	var aFrames, bFrames []frame
	drain := func(ch <-chan []byte, sink *[]frame) {
		for f := range ch {
			if len(f) < 4 {
				continue
			}
			pid := binary.LittleEndian.Uint32(f[:4])
			uid := int32(-1)
			if len(f) >= 8 {
				uid = int32(binary.LittleEndian.Uint32(f[4:8]))
			}
			mu.Lock()
			*sink = append(*sink, frame{pid, uid})
			mu.Unlock()
		}
	}
	go drain(chA, &aFrames)
	go drain(chB, &bFrames)

	newState := func(uid uint32, name string, icon int32, x, y int32) *PlayerState {
		st := &PlayerState{
			UID: uid, Name: name, Icon: icon, Level: 1, SceneState: SceneState{SceneID: 1002, PosX: x, PosY: y}, HP: 100, HPMax: 100, MP: 50, MPMax: 50,
			// 非 nil 空切片：让 Normalize 不再补默认灵兽/法宝，减少 406/395 噪声。
			SummonState: SummonState{Summons: []SummonInstance{}}, FabaoState: FabaoState{FabaoList: []FabaoInstance{}},
		}
		st.Normalize()
		return st
	}
	stA := newState(1001, "A", 10001, 100, 100)
	stB := newState(1002, "B", 10002, 105, 100)

	srv.Login().spawnActor(sessA, stA)           // A 登录并在场景 1002
	srv.Login().sendEnterGame(sessA, stA, false) // A 完整进图（含 600ms）
	srv.Login().spawnActor(sessB, stB)           // B 登录同场景：Enter 广播给 A
	srv.Login().sendEnterGame(sessB, stB, false) // B 完整进图：pushScenePlayers 把 A 推给 B

	assertFrames := func(sink *[]frame, wantUID uint32, label string) {
		t.Helper()
		want := map[uint32]bool{290: false, 17: false, 82: false}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, f := range *sink {
				if f.uid == int32(wantUID) {
					if _, ok := want[f.pid]; ok {
						want[f.pid] = true
					}
				}
			}
			done := true
			for _, ok := range want {
				if !ok {
					done = false
				}
			}
			mu.Unlock()
			if done {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		dump := append([]frame(nil), *sink...)
		mu.Unlock()
		for pid, ok := range want {
			if !ok {
				t.Fatalf("%s 未收到 uid=%d 的 pid=%d 帧；该方向已收帧=%v", label, wantUID, pid, dump)
			}
		}
	}

	// 方向 1：Enter 广播（A ← B）
	assertFrames(&aFrames, stB.UID, "Enter广播(A←B)")
	// 方向 2：进场补推（B ← A）—— 真机失效的方向
	assertFrames(&bFrames, stA.UID, "补推(B←A)")

	// 顺序诊断：A 的 17 是否早于 B 自己的 user_login_finish(300)。
	// 若早于，说明补推帧在“登录完成”之前投递，客户端可能尚未接受远端实体。
	mu.Lock()
	firstA17, first300 := -1, -1
	for i, f := range bFrames {
		if f.pid == 17 && f.uid == int32(stA.UID) && firstA17 < 0 {
			firstA17 = i
		}
		if f.pid == 300 && first300 < 0 {
			first300 = i
		}
	}
	t.Logf("B 侧帧序：首个 A 的 17 @%d，首个 300 @%d，A17 早于 300=%v（A方向总帧=%d, B方向总帧=%d）",
		firstA17, first300, firstA17 >= 0 && first300 >= 0 && firstA17 < first300, len(aFrames), len(bFrames))
	mu.Unlock()
}
