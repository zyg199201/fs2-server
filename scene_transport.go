package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"sync"
	"time"
)

// scene_transport.go —— 客户端跨场景传送表 info_scene_transport.lua 的导出数据。
//
// 【为什么需要这张表】
// 498 号协议（rpc_server_goto_position）客户端**只发一个 int32**，服务端此前
// 误按 [i32 x][i32 y] 两个 int32 解析，第二个越界得 0 → st.PosY 被写成 0，
// 玩家坐标被写坏（A19，详见 2026-12-05 东海龙宫杀劫阻塞项玩法补全设计 §2.5）。
//
// 【那个 int32 到底是什么】
// 客户端有两类调用点，语义不同：
//   - game/scene/transport.lua:205 / 226 / 260 —— `rpc_server_goto_position(ctx, point.index)`，
//     其中 point.index 来自 game/scene/transport.lua:12 的 `for index, item in ipairs(scene_transport_info)`
//     → 是**本表的 1-based 索引**（跨场景传送点跳转，触发条件 point.is_jump）。
//   - game/panel/team/return_team_panel.lua:68/77 与 game/other/addition_func.lua:1879
//     —— `rpc_server_goto_position(ctx, uid)`，是**玩家 uid**（跟随队长 / 跟随玩家）。
//
// 所以服务端按「先玩家 uid、再传送表索引、都不中则保守回退」三段分派。
//
// 【索引对齐是硬要求】
// 本表的 Entries[0] 必须对应客户端 ipairs 的第 1 条。顺序错位会让跨场景跳转到
// 错误地点。scene_transport_internal_test.go 有一条测试逐条比对客户端 .dec 原文。
type SceneTransportEntry struct {
	// Index 是客户端的 1-based 下标（ipairs 顺序）。
	// 数据文件里没有该字段，由加载时按数组位置回填——
	// 必须与 scene_transport.json 的 transports[].index 严格一致，不可重排。
	Index      int32  `json:"-"`
	Start      string `json:"start"` // "场景,x,y"
	Dest       string `json:"dest"`  // "场景,x,y"
	StartScene int32  `json:"start_scene"`
	StartX     int32  `json:"start_x"`
	StartY     int32  `json:"start_y"`
	DestScene  int32  `json:"dest_scene"`
	DestX      int32  `json:"dest_x"`
	DestY      int32  `json:"dest_y"`
	Type       string `json:"type"` // "npc" / "场景"
	Grade      int32  `json:"grade"`
	FreeGrade  int32  `json:"freegrade"`
	Cash       int32  `json:"cash"`
}

type SceneTransportDataFile struct {
	Meta struct {
		Source string `json:"source"`
		Note   string `json:"note"`
		Count  int    `json:"count"`
	} `json:"meta"`
	Entries []*SceneTransportEntry `json:"entries"`
}

func LoadSceneTransportData() (*SceneTransportDataFile, error) {
	return LoadSceneTransportDataFromFS(assets.EmbedAll)
}

func LoadSceneTransportDataFromFS(fsys fs.FS) (*SceneTransportDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/scene_transport_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 scene_transport_data.json: %w", err)
	}
	var d SceneTransportDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 scene_transport_data.json: %v", err)
	}
	// 回填 1-based index：客户端 ipairs(scene_transport_info) 的顺序即权威下标，
	// data.json 按同序导出，故位置 +1 就是 index。
	for i, e := range d.Entries {
		if e != nil {
			e.Index = int32(i + 1)
		}
	}
	return &d, nil
}

// ByIndex 按客户端的 1-based 索引取传送点。
// 客户端发来的 index 直接来自 ipairs，故此处 index=1 对应 Entries[0]。
func (d *SceneTransportDataFile) ByIndex(index int32) (*SceneTransportEntry, bool) {
	if d == nil || index < 1 || int(index) > len(d.Entries) {
		return nil, false
	}
	e := d.Entries[index-1]
	if e == nil {
		return nil, false
	}
	return e, true
}

// Count 返回表条目数（用于越界判定与自检）。
func (d *SceneTransportDataFile) Count() int {
	if d == nil {
		return 0
	}
	return len(d.Entries)
}

// —— 踩点自动传送（服务端补位）——
//
// 为什么必须服务端做（真机 2026-12-07）：
// 客户端只有两处会触发传送阵——
//  1. context2.lua:1175 get_dest()：只在**点击小地图**时调用一次；
//  2. transport.lua:252 on_stop：只在**寻路走到**传送点时调用。
// 玩家自己走到传送阵上站着，两处都不会触发，表现为"站上去毫无反应"
//（日志实证：13:25:13 POS_REPORT 落到 (506,194) 后零请求）。
//
// 判定口径与客户端 get_dest 保持完全一致，避免两边行为分叉：
//
//	if info.type == "场景" 且 dx*dx + dy*dy < 36  →  传送
//
// 即：只认 type=场景（npc 类型由 NPC 菜单播）、距离 < 6 格。

// transportLatch 记录"刚被传送落地"的玩家，屏蔽落地瞬间的再次触发。
//
// 为什么需要：入口落点与出口传送点往往只隔 6~7 格（5019: 落点(54,15) vs
// 出口(59,11) = 6.40 格；5020: 落点(38,10) vs 出口(43,6) = 6.40 格），
// 正好卡在 6 格阈值边缘。玩家进场后有一个微小位移就会掉进阈值内，
// 于是"刚进药店就被弹出来"。锁存到玩家真正离开触发区才解除。
var transportLatch sync.Map // uid -> latchState

type latchState struct {
	scene   int32
	entry   int32 // 刚走过的入口 index（同 index 不再触发）
	armedAt time.Time
}

// markTransportLanding 记录一次传送落地，屏蔽该入口的立即重触发。
func (svc *TransportService) markTransportLanding(uid uint32, scene int32) {
	transportLatch.Store(uid, latchState{scene: scene, armedAt: time.Now()})
}

// transportLatched 判断该玩家在该场景是否仍处于落地锁存期。
//
// 释放条件（任一）：
//   - 距落地已超过 3 秒（玩家有足够时间走出触发区）；
//   - 场景变了（换图后旧锁存无关）。
func transportLatched(uid uint32, scene int32) bool {
	v, ok := transportLatch.Load(uid)
	if !ok {
		return false
	}
	ls := v.(latchState)
	if ls.scene != scene {
		transportLatch.Delete(uid)
		return false
	}
	if time.Since(ls.armedAt) > 3*time.Second {
		transportLatch.Delete(uid)
		return false
	}
	return true
}

// maybeAutoTransport 在坐标落点后检查是否踩在传送阵上，命中则主动传送。
//
// 调用点：HandleMove 的 498 绝对坐标分支、37 积分落点之后（见 quest.go）。
// 飞行中直接返回（用户要求：飞行中屏蔽传送节点，不允许进入药店/钱庄）。
func (svc *TransportService) maybeAutoTransport(st *PlayerState, sess *session) {
	if svc.Server == nil || st == nil || sess == nil || svc.SceneTransport == nil {
		return
	}
	// 飞行中一律不触发：既避免打断飞行轨迹，也符合"飞行时不能进店"的预期。
	if svc.Quest().isFlyingState(st) {
		return
	}
	// 刚被传送落地：等玩家走出触发区（或锁存超时）再判定，防止立刻弹回。
	if transportLatched(st.UID, st.SceneID) {
		return
	}
	e := svc.SceneTransport.NearbyScenePortal(st.SceneID, st.PosX, st.PosY)
	if e == nil {
		return
	}
	log.Printf("transport: uid=%d 站上传送阵 index=%d (%d,%d) 自动传送 -> scene=%d pos=(%d,%d)",
		st.UID, e.Index, e.StartX, e.StartY, e.DestScene, e.DestX, e.DestY)
	svc.markTransportLanding(st.UID, st.SceneID)
	if !svc.Login().ReenterSceneFor(st.UID, e.DestScene, e.DestX, e.DestY) {
		log.Printf("transport: uid=%d 站上传送阵投递失败 index=%d", st.UID, e.Index)
	}
}

// transportNearRadiusSq 是踩上传送阵的判定半径平方。
//
// **必须与客户端 context2.lua:1175 get_dest() 完全一致**：
//
//	if dx*dx + dy*dy < 36 then  return dest_pos  end
//
// 即距离 < 6 格。两边口径一旦分叉，就会出现"客户端觉得到了、服务端觉得没到"
// 或反之的错位（真机 2026-12-07 药店进不去/进去又被弹出，根源都在这条边界上）。
const transportNearRadiusSq = 36

// NearbyScenePortal 返回玩家当前坐标脚下（6 格内）的传送阵。
//
// 只匹配与客户端 get_dest 相同的条件：
//   - 同场景；
//   - type == "场景"（npc 类型由 NPC 菜单触发，不参与踩点自动传送）；
//   - dx*dx + dy*dy < 36。
//
// 多个命中时取距离最近的一个（客户端因为数据里同坐标的 npc 点被 type 过滤掉了，
// 实际不会出现多命中；这里取最近是为了行为可预测）。
func (d *SceneTransportDataFile) NearbyScenePortal(scene, x, y int32) *SceneTransportEntry {
	if d == nil {
		return nil
	}
	var best *SceneTransportEntry
	bestDist := int32(transportNearRadiusSq)
	for _, e := range d.Entries {
		if e == nil || e.Type != "场景" || e.StartScene != scene {
			continue
		}
		dx := e.StartX - x
		dy := e.StartY - y
		if dist := dx*dx + dy*dy; dist < bestDist {
			bestDist = dist
			best = e
		}
	}
	return best
}
