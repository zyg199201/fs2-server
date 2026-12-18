package fs2server

// quest_move.go —— 移动路径/剧情开始等（由 quest.go 拆分，仅文件组织调整，语义不变）。

import (
	worldpkg "fs2server/internal/world"
	"log"
	"math"
	"os"
	"time"
)

// applyMovePath 从 37 包推算这一秒的位移。
//
// speed01 是本次位移使用的速度，单位 0.01 格/秒（地面 = MoveSpeedHundredths()，
// 飞行 = 786 下发的格/秒 × 100，见 HandleMove 的调用点）。
// limitByPath=true 时单包位移不超过路径步数 n（地面寻路语义：路径短就不该多走）；
// 飞行时客户端是连续推进，n 不代表实际走过的距离，必须传 false，否则一包只走
// n 格 —— 这正是"飞行中服务端坐标越落越远"的原因之一。
// 37 包没有绝对坐标：msg_player_move_path_s 只有 path（方向序列）+ timestamp
// （客户端恒填 0，见 rpc.cfg）。path 是「当前寻路方向序列」，不是已走增量。
// 旧实现按固定步长 7 格/包估算，实际走速或发包间隔一变就漂移十几格——真机
// 表现为客户端站在传送阵上、服务端却认为在 10 格外（2026-12-05 传送阵无法触发）。
//
// 新实现按相邻 37 包的时间差积分：位移 = 速度(格/秒) × dt，方向取包内净方向。
// 速度可用 FS2_MOVE_SPEED 覆盖（单位 0.01 格/秒，默认 600 = 6 格/秒，来自
// 「走 25 格共 4 包」的真机实测反推）。
func applyMovePath(payload []byte, dt time.Duration, speed01 int32, limitByPath bool) (sx, sy int32, ok bool) {
	if len(payload) < 12 {
		return 0, 0, false
	}
	n := int(readI32(payload, 4))
	// 真机校准：n=1 的单方向包是转向/起步瞬间（如启程第一帧 07、02、06），
	// 不代表走过的位移；把它们计入会多算 20 格。真正寻路包恒为 11 字节。
	if n < 2 || n > 64 || 8+n+4 > len(payload) {
		return 0, 0, false
	}
	var dx, dy int32
	for _, d := range payload[8 : 8+n] {
		if d >= 1 && d <= 8 {
			dx += moveDirDX[d]
			dy += moveDirDY[d]
		}
	}
	if dx == 0 && dy == 0 {
		return 0, 0, false
	}
	// 时间积分：无基准（重登/进场景后首包）按 1 秒计；挂机卡顿后封顶 2 秒，
	// 避免一次大 dt 把角色瞬移出十几格。
	ms := dt.Milliseconds()
	if ms <= 0 {
		ms = 1000
	}
	if ms > 2000 {
		ms = 2000
	}
	if speed01 <= 0 {
		speed01 = MoveSpeedHundredths()
	}
	length := speed01 * int32(ms) / 100000 // 格
	if length < 1 {
		length = 1
	}
	if limitByPath && length > int32(n) {
		length = int32(n) // 地面：一包最多覆盖 n 步路径
	}
	// 净方向归一化：主轴吃满 length，副轴按比例，斜向不额外多走。
	if ax, ay := absI32(dx), absI32(dy); ax >= ay {
		sx = signI32(dx) * length
		sy = signI32(dy) * (length * ay / ax)
	} else {
		sy = signI32(dy) * length
		sx = signI32(dx) * (length * ax / ay)
	}
	return sx, sy, true
}

// applyMovePathF 是 applyMovePath 的浮点版本，口径完全一致，只是不做整数截断。
//
// 为什么要它：客户端是任意角度移动（原版口径），37 包只带 8 向字节。如果按
// `applyMovePath` 把位移截成整数，副轴每包都被舍掉，长期方向会退化 —— 实测
// 客户端沿 -8.7° 走 28 格，服务端走成了 45°，垂直方向偏了 19 格。浮点结果
// 交给 `session.moveAccX/Y` 累积，凑够一格才真正走，8 度方向就变成
// 「约 7 包走一格 y」。
func applyMovePathF(payload []byte, dt time.Duration, speed01 int32, limitByPath bool) (fx, fy float64, ok bool) {
	if len(payload) < 12 {
		return 0, 0, false
	}
	n := int(readI32(payload, 4))
	if n < 2 || n > 64 || 8+n+4 > len(payload) {
		return 0, 0, false
	}
	var dx, dy int32
	for _, d := range payload[8 : 8+n] {
		if d >= 1 && d <= 8 {
			dx += moveDirDX[d]
			dy += moveDirDY[d]
		}
	}
	if dx == 0 && dy == 0 {
		return 0, 0, false
	}
	// 时间积分用**浮点秒**，不要先截成整数毫秒。
	//
	// 原来 `ms := dt.Milliseconds()` 把 166.7ms 截成 166ms，每包少积分 0.4%；
	// 客户端「踏到格心发一包」是 1/6 秒一格，服务端却只积出 0.996 格 ——
	// 走 250 格就凭空少一格（实测 17 格少 1 格）。截断误差是系统性的，不是抖动，
	// 会一直累积，所以必须消掉。
	sec := dt.Seconds()
	if sec <= 0 {
		sec = 1 // 无基准（重登/进场景后首包）按 1 秒计
	}
	// 走路一包 dt 正常是 160ms（≈0.96 格）。封顶 0.5s 是为了让"客户端发包
	// 突然漏一拍"最多变成走 3 格，不至于在日志里出现一步跳 4 格（实测过
	// `d=(0,-4)`：客户端只挪了半格，服务端却冲出去 4 格）。
	if sec > 0.5 {
		sec = 0.5
	}
	if speed01 <= 0 {
		speed01 = MoveSpeedHundredths()
	}
	length := float64(speed01) / 100.0 * sec
	// 不再向上取到整 1 格：160ms 的真实积分是 0.96 格，硬抬到 1 会让服务端
	// 每包都快 4%，一分钟就领先好几格。
	if length < 0.2 {
		length = 0.2
	}
	if limitByPath && length > float64(n) {
		length = float64(n)
	}
	// 单位化后再乘长度：净方向（比如 7:1 的斜向）按真实比例分配，不再主轴吃满
	norm := math.Hypot(float64(dx), float64(dy))
	return float64(dx) / norm * length, float64(dy) / norm * length, true
}

// absI32 / signI32 是 37 位移归一化的最小辅助。
// moveSpeedHundredthsDefault 是玩家走路速度，单位 0.01 格/秒：600 = 6 格/秒。
// 真机实测反推（走 25 格共 4 包），与 applyMovePath 的积分口径同源。
const moveSpeedHundredthsDefault int32 = 600

// MoveSpeedHundredths 返回玩家走路速度，单位 0.01 格/秒（默认 600 = 6 格/秒）。
// 可用 FS2_MOVE_SPEED 覆盖，与 applyMovePath 的移动模型保持同一口径。
//
// 为什么飞行也要读它：客户端 do_flight 把 786 的 speed **直接**写进
// fchar+0x334（= get_fly_speed()），与 get_run_speed()（fchar+0x328）同一单位���
// （C++ 0xA4DAFD `fild [speed]` → 0xA4DB03 `fstp [fchar+0x334]`）。
// 所以「飞行速度 220%」的正确换算就是 walkSpeed × 220%，不能另设基数。
func MoveSpeedHundredths() int32 {
	v := envI32("FS2_MOVE_SPEED", moveSpeedHundredthsDefault)
	if v < 100 {
		v = 100
	}
	return v
}

func absI32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func signI32(v int32) int32 {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}

// HandleMove 处理 37/498。
// 37：客户端寻路方向序列 → 按 FS2_MOVE_STEP 缩放推算坐标并落盘（重登录还原用）。
// 498：点地面，客户端上报绝对 x/y → 直接落库 + 回 494（权威坐标）。
func (svc *QuestService) HandleMove(sess *session, payload []byte, reply bool) {
	dump := os.Getenv("FS2_DUMP_MOVE") != ""
	if dump {
		log.Printf("DUMP_MOVE reply=%v len=%d payload=%x", reply, len(payload), payload)
	}
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State

	// 注意：291 lock=1 只禁止玩家**手动点击地面**（客户端 is_following() 拦输入），
	// 不拦服务端位置上报。被 494 驱动的跟随队员，客户端 goto_dest 仍会正常发 37；
	// 服务端必须接收并落库/广播，否则队长屏幕上队员原地不动、30 不同步、341 蓝点也不动。
	// 因此这里**不**按队伍状态拦截移动包：跟随位置同样走 37 上报，服务端需权威坐标。
	if !reply {
		oldX, oldY := st.PosX, st.PosY
		// 时间积分基准：相邻 37 包的到达间隔（见 applyMovePath）。停止/转向包也
		// 更新时间基准，否则停下后重新起步的第一包会按大 dt 一次跳很远。
		now := time.Now()
		var dt time.Duration
		if !sess.lastMoveAt.IsZero() {
			dt = now.Sub(sess.lastMoveAt)
		}
		sess.lastMoveAt = now
		// 【飞行中一律不按 37 积分】—— 真机 2026-12-07 12:14 飞行卡死的根因。
		//
		// 飞行位移完全由客户端 fs.fmoveaction 用 get_fly_speed() 自主完成，
		// 客户端一边飞一边发的 37 只是**稀疏的方向采样**：日志实测同一段飞行里
		// dt=1.55s 一次跳 21 格、下一包又倒退 10 格（474,162 -> 464,162）。
		// 用这些采样按速度积分，服务端算出的位置必然大幅抖动；
		// 而这个抖出来的坐标会被 793/784 当作落地坐标下行，
		// 客户端 do_landing 的 char.force_to(x,y) 把角色硬拉到不可走格
		//（或直接卡在寻路中间点上），表现就是"飞行后卡在一个坐标无法移动"。
		//
		// 正确口径：飞行中 st.PosX/PosY 只由 498 绝对坐标上报（下方 ⓪ 分支）
		// 维护；37 在飞行期间只用来刷新 sess.lastMoveAt（落地后走速积分的基准），
		// 不产生任何位移。落地（793/789 清 FlySpeed）后 37 恢复正常积分。
		if st.FlySpeed > 0 {
			return
		}
		speed01 := MoveSpeedHundredths()
		limitByPath := true
		sx, sy, ok := applyMovePathF(payload, dt, speed01, limitByPath)
		if ok {
			// 浮点位移累加进亚格余量，凑够一整格才真正移动（见 applyMovePathF）
			sess.moveAccX += sx
			sess.moveAccY += sy
			ix := int32(math.Trunc(sess.moveAccX))
			iy := int32(math.Trunc(sess.moveAccY))
			sess.moveAccX -= float64(ix)
			sess.moveAccY -= float64(iy)
			if ix != 0 || iy != 0 {
				// 逐格推进：中间隔着墙就停在墙前。以前是 `PosX += sx` 直接加净位移，
				// dt=1s 一次 6 格会把墙、香炉、建筑整段穿过去（改包也拦不住）。
				// 阻挡数据见 walkgrid.go。
				st.PosX, st.PosY = AdvanceWalkable(st.SceneID, st.PosX, st.PosY, ix, iy)
				// 硬边界：钳进本场景的格网（`fsm.block` 表，见 scenegrid.go）。
				// 以前这里是写死的 0..999，对 1002（707×432）等于没钳 —— 客户端 M1
				// 不做边界判断，一条 auto-walk 就能把角色走到 1029 格，存档跟着越界。
				st.PosX, st.PosY = worldpkg.ClampToScene(st.SceneID, st.PosX, st.PosY)
				if dump {
					log.Printf("MOVE_CALC uid=%d (%d,%d) -> (%d,%d) d=(%d,%d) net=(%d,%d)",
						st.UID, oldX, oldY, st.PosX, st.PosY, st.PosX-oldX, st.PosY-oldY, ix, iy)
				}
				// 静态 NPC 视野增量同步：只推进入视野的 add_npc，对离开视野的发 41。
				if !svc.DisableNPCPush {
					svc.NPC().syncSceneNPCView(sess, st.SceneID, st.PosX, st.PosY, false, true)
				}
				svc.saveCoord(st, "move_path")
				svc.sceneOnMove(st)
				// 序章 travel 到达判定（37 积分落点；与 EscortAfterMove 同样挂移动钩子）。
				svc.newbie().NewbieOnMove(st, sess)
				// 主线 travel 到达判定（jq_newM* 走到配置坐标后自动推进 step）。
				svc.QuestOnMove(sess, st)
				svc.escort().EscortAfterMove(st, sess, oldX, oldY)
				if svc.ShajieStageMove != nil {
					svc.ShajieStageMove(st.UID, st.SceneID, st.PosX, st.PosY)
				}
				// 队伍成员快照同点回写（S0-5）：341 位置广播/队伍面板读的是 TeamMember
				if svc.Teams != nil {
					svc.Teams.UpdateMemberPos(st.UID, st.SceneID, st.PosX, st.PosY)
				}
				// 移动落点后主动推 341：只改快照不发包，队友客户端的小地图蓝点不会动。
				if svc.TeamPosPush != nil {
					svc.TeamPosPush(st.UID)
				}
				// 踩上传送阵则自动传送（客户端只在点小地图/寻路经过时判定，
				// 自己走到阵上站着不会触发 —— 真机 2026-12-07 药店进不去）。
				svc.Transport().maybeAutoTransport(st, sess)
				// 队长落点后驱动未暂离队员跟随（发 494，客户端自动寻路）。
				svc.driveFollowers(st)
				if st.PosX == oldX && st.PosY == oldY {
					// 一步都没走成（顶墙 / 顶边界）：清掉亚格余量，
					// 否则余量会一直攒着，等玩家换个方向时一次跳出好几格
					sess.moveAccX, sess.moveAccY = 0, 0
				}
			}
			return
		}
		return
	}

	// pid=498：rpc_server_goto_position，客户端**只发一个 int32**。
	//
	// 【历史 bug（A19）】此前误按 [i32 x][i32 y] 两个 int32 读，第二个越界得 0，
	// 于是 st.PosY 被写成 0 —— 玩家坐标被写坏。本玩法的坐标判定（就近匹配 + 容差）
	// 直接依赖坐标，不修则判定必然误判。
	//
	// 【实参的真实语义】客户端两类调用点：
	//   - game/scene/transport.lua:205/226/260 → point.index，是**跨场景传送表的
	//     1-based 索引**（ipairs，见 scene_transport.go）；
	//   - game/panel/team/return_team_panel.lua:68/77 与 game/other/addition_func.lua:1879
	//     → **玩家 uid**（跟随队长 / 跟随玩家）。
	//
	// 【分派顺序】先客户端定时坐标上报（魔术区间 10 亿级，见 ⓪ 分支），
	// 再玩家 uid（uid 数量级远大于传送表的 56，天然不撞车），再传送表索引；
	// 都不中则保守回退 —— 回 494 带自己当前坐标，客户端原地不动。
	// 除 ⓪ 上报分支外，其余分支都不把该值直写 st.PosX/st.PosY。
	if len(payload) < 8 {
		svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
		return
	}
	target := readI32(payload, 4)

	// 诊断探针（临时）：客户端在 enter_fight / 战斗定时器里上报 2000000001/2，
	// 用来确认战斗期间 498 通道是否可用。确认后删除本段。
	if target == 2000000001 || target == 2000000002 {
		has := sess.getBattle() != nil
		active, finishing := false, false
		if has {
			active, finishing = sess.getBattle().Active, sess.getBattle().Finishing
		}
		log.Printf("PROBE498 uid=%d target=%d battle=%v active=%v finishing=%v", st.UID, target, has, active, finishing)
		return
	}

	// ⓪-a 客户端战斗全灭确认：客户端检测到敌方全部死亡后主动上报固定值
	// 2,000,000,000（见 scene/scene.lua），请求立即收场。服务端再校验一次
	// 全灭，防止误报；收场等待中收到则直接结束等待，尚未收场则用短延迟收场。
	if target == 2000000000 {
		if fs := sess.getBattle(); fs != nil {
			if fs.Finishing {
				fs.finishConfirmOnce.Do(func() {
					if fs.FinishConfirm != nil {
						close(fs.FinishConfirm)
					}
					log.Printf("fight: uid=%d 客户端确认全灭，提前结束收场等待", st.UID)
				})
			} else if fs.Active && fs.aliveMustKillEnemies() == 0 {
				fs.FinishDelay = 1500 * time.Millisecond
				log.Printf("fight: uid=%d 客户端确认全灭，立即收场", st.UID)
				svc.Fight().FinishFight(fs, sess, true)
			}
		}
		return
	}

	// ⓪ 客户端定时坐标上报：10 亿 + x*10000 + y（见客户端 scene/scene.lua）。
	// 37 移动包不带绝对坐标，服务端按方向/时间积分必然漂移；客户端在副本场景
	// 2202 每 0.5 秒主动上报一次真实格坐标，用于把推算值校正回权威值。
	// 该区间远高于玩家 uid（10 万级）与传送表索引（<100），不会冲突。
	// 不回 494：否则客户端每秒触发一次 rpc_client_goto_position 寻路动画。
	if target >= 1000000000 {
		v := int64(target) - 1000000000
		x, y := int32(v/10000), int32(v%10000)
		if x >= 0 && y >= 0 && x < 10000 && y < 10000 {
			// 客户端报上来的绝对坐标也要过场景边界：它会照着自己越界的坐标报
			x, y = worldpkg.ClampToScene(st.SceneID, x, y)
		}
		if x >= 0 && y >= 0 && x < 10000 && y < 10000 && (x != st.PosX || y != st.PosY) {
			oldX, oldY := st.PosX, st.PosY
			st.PosX, st.PosY = x, y
			// 只在开启移动调试或校正幅度较大（>3 格，说明推算已漂移）时打印，避免刷屏。
			if dump || absI32(x-oldX) > 3 || absI32(y-oldY) > 3 {
				log.Printf("POS_REPORT uid=%d (%d,%d) -> (%d,%d)", st.UID, oldX, oldY, x, y)
			}
			// 客户端坐标上报是 37 积分漂移的校正点，同样做 NPC 视野增量同步。
			if !svc.DisableNPCPush {
				svc.NPC().syncSceneNPCView(sess, st.SceneID, st.PosX, st.PosY, false, true)
			}
			// 坐标上报可达数包/秒，落盘按 2 秒节流，避免逐包写玩家 JSON。
			if svc.posPersistDue(st.UID, 2*time.Second) {
				svc.saveCoord(st, "pos_report")
			}
			svc.sceneOnMove(st)
			// 序章 travel 到达判定（498 客户端坐标上报点，每 0.5s 校正）。
			svc.newbie().NewbieOnMove(st, sess)
			// 主线 travel 到达判定（同一落点口径）。
			svc.QuestOnMove(sess, st)
			svc.escort().EscortAfterMove(st, sess, oldX, oldY)
			if svc.ShajieStageMove != nil {
				svc.ShajieStageMove(st.UID, st.SceneID, st.PosX, st.PosY)
			}
			if svc.Teams != nil {
				svc.Teams.UpdateMemberPos(st.UID, st.SceneID, st.PosX, st.PosY)
			}
			// 同上：站着也可能正踩在传送阵上（客户端不会自己检测）。
			svc.Transport().maybeAutoTransport(st, sess)
		}
		return
	}

	// ① 跟随语义：目标是某个在线玩家 → 回 494 带对方的场景与坐标。
	if target >= 0 {
		if other := svc.PlayerOf(uint32(target)); other != nil {
			log.Printf("goto: uid=%d 跟随 uid=%d -> scene=%d pos=(%d,%d)",
				st.UID, target, other.SceneID, other.PosX, other.PosY)
			svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), other.SceneID, other.PosX, other.PosY))
			return
		}
	}

	// ② 跨场景传送语义：目标是传送表的 1-based 索引 → **真正把玩家传送过去**。
	//
	// 【历史 bug（真机 2026-12-07 12:14 飞行卡死）】这里原来只回 494 带 dest 坐标、
	// 不切场景。客户端 goto_dest 收到异场景坐标后会再走一遍 search_path，而
	// search_path 的第一站又是**当前场景的传送点**，于是 hero 在传送点原地打转：
	// 表现就是"飞行路过传送阵后卡住不动"（客户端反复 498→494，坐标不再前进）。
	//
	// 正确做法：走 ReenterSceneFor（28 进图全序列；飞行中会先下发 784 落地再重建
	// 场景，见 login.go reenterSceneMsg.Apply）。客户端落地后 on_fly_end 会触发
	// on_hero_enter_scene，goto_dest 在新场景里继续走向最终目的地。
	if e, ok := svc.SceneTransport.ByIndex(target); ok {
		// 【飞行中屏蔽传送节点】—— 用户需求 + 真机卡死根因（2026-12-07）。
		//
		// 客户端 context2.lua 的 get_dest 判定是
		//     if dx*dx + dy*dy < 36 then  return dest_pos  end   -- 6 格半径
		// 并**不判断是否在飞行**。于是飞过传送点 6 格内就会被自动判定"踏入"，
		// 客户端发 498 请求传送，飞行轨迹被生生打断；落地坐标又被 784 拉到
		// 积分的抖动值上，最终卡在传送点原地（12:14 卡在 (474,162) 即此）。
		//
		// 处理：飞行中一律拒绝，只回 494 带自己当前坐标（客户端原地不动、
		// 继续飞）。落地后（793/789 清 FlySpeed）再走正常传送。
		if svc.isFlying(st.UID) {
			log.Printf("transport: uid=%d 飞行中拒绝传送 index=%d（落地后再试）", st.UID, target)
			svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
			return
		}
		// 目标场景落地后先锁存，避免落点正好压在本场景出口传送阵的 6 格触发圈里
		// 被立刻弹回（真机 2026-12-07 13:03：进药店 2 秒就被弹回主城）。
		svc.Transport().markTransportLanding(st.UID, e.DestScene)
		if svc.Login().ReenterSceneFor(st.UID, e.DestScene, e.DestX, e.DestY) {
			log.Printf("transport: uid=%d 传送阵 index=%d (%d,%d,%d) -> scene=%d pos=(%d,%d)",
				st.UID, target, e.StartScene, e.StartX, e.StartY, e.DestScene, e.DestX, e.DestY)
			return
		}
		// 投递失败（actor 已关闭 / In 队列满）才退回只回 494，至少不让客户端干等。
		log.Printf("transport: uid=%d 传送阵 index=%d 投递失败，退回 494", st.UID, target)
		svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), e.DestScene, e.DestX, e.DestY))
		return
	}

	// ③ 不可识别：保守回退，回自己当前坐标（客户端原地不动）。
	// 这条以前**没有任何日志**，真机排障时完全看不见线索（2026-12-07 卡死
	// 排查就因为这里静默而多绕了几轮）。现在补一条，方便定位客户端发来的怪 target。
	log.Printf("goto: uid=%d 无法识别的 target=%d（非玩家/非传送 index），回 494 原地",
		st.UID, target)
	svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
}

// isFlying 判断玩家此刻是否处于飞行状态。
//
// 双判据（任一成立即视为飞行中）：
//   - st.FlySpeed > 0：786 下发时写入、793/789 清零，是最直接的"客户端正在飞"信号；
//   - Teams.IsFlying(uid)：起飞时置位、落地/下线清除，跨组件共享的同义状态。
//
// 两个都查是有意为之：FlySpeed 只活在一次飞行内（切场景也会被清零），
// 而 Teams 标记能覆盖"起飞后 actor 尚未处理落地消息"的窗口。
func (svc *QuestService) isFlying(uid uint32) bool {
	if svc.Server == nil {
		return false
	}
	// 先查档案表（生产路径：Players 里一定有条目）。
	if st := svc.PlayerOf(uid); st != nil && st.FlySpeed > 0 {
		return true
	}
	if svc.Teams != nil {
		return svc.Teams.IsFlying(uid)
	}
	return false
}

// isFlyingState 直接按给定的 State 判定飞行（优先用调用方手里那份，
// 避免依赖 Players 表里一定登记过——测试与"建号后未 SetPlayer"的窗口都依赖这点）。
func (svc *QuestService) isFlyingState(st *PlayerState) bool {
	if st != nil && st.FlySpeed > 0 {
		return true
	}
	if svc.Server != nil && svc.Teams != nil && st != nil {
		return svc.Teams.IsFlying(st.UID)
	}
	return false
}

// sceneOnMove 把玩家最新格坐标同步进场景并广播给同场景其他人（S0-8）。
// HandleMove 是"移动落点"的权威点（37 路径推算 / 498 点地面）；此前只改
// st.PosX/PosY 落盘，从不通知 Scene，导致别人看不到你移动。
// 场景不存在（未登录/未 JoinScene）时静默忽略。
func (svc *QuestService) sceneOnMove(st *PlayerState) {
	if svc.Server == nil || st == nil || svc.World == nil {
		return
	}
	sc := svc.World.SceneOf(st.UID)
	if sc == nil {
		return
	}
	sc.OnMove(st.UID, float32(st.PosX), float32(st.PosY))
}

// itoaI32 简单 int32 -> 十进制字符串（避免 strconv 导入冲突）。
func itoaI32(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := [12]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// BuildStoryStart 构造 pid=481 rpc_client_start_story：
//
//	[u32 pid=481][str story_id][str selfid][i32 story_args.id]
//
// story_id 客户端必须存在对应的 data/story/<story_id>.lua 脚本；
// selfid 传 uid 字符串（客户端 story_runner 用它定位玩家角色外观）。
func BuildStoryStart(storyID string, selfID string, argsID int32) []byte {
	p := u32LE(481)
	p = append(p, strLE(storyID)...)
	p = append(p, strLE(selfID)...)
	p = append(p, i32LE(argsID)...)
	return p
}
