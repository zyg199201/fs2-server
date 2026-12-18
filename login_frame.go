package fs2server

// login_frame.go —— 角色详情与帧辅助（由 login.go 拆分，仅文件组织调整，语义不变）。

import (
	"encoding/binary"
	"log"
	"os"
)

// sendPlayerDetail 发 290。80 update_player 与进图三连共用。
func (svc *LoginService) sendPlayerDetail(sess *session, st *PlayerState) {
	icon := st.Icon
	if icon == 0 {
		icon = defaultIcon
	}
	svc.sendPacket(sess, BuildPlayerDetail(
		int32(st.UID), icon, PlayerDetailVersion, int32(st.Level),
		st.Name, st.Title, st.Faction,
		st.School, int32(st.JIngjie),
	))
}

// logout 下线：存档 + 注销在线表 + 关 actor。只跑一次。
//
// 场景成员清理（S0-8）：先 World.LeaveScene 广播 pid=41 del_char 并删 uidScene，
// 再 Unregister。顺序不能反——LeaveScene 靠 uidScene 反查场景，Unregister 会删索引。
func (svc *LoginService) logout(sess *session) {
	if sess == nil {
		return
	}
	sess.logoutOnce.Do(func() {
		// 标记连接已死：sendBattleTo 据此跳过战斗会话表里的陈旧条目。
		sess.closed.Store(true)
		a := sess.actor
		if a == nil {
			return
		}
		// 属主判定（S1-4 顶号）：同 uid 重登录会覆盖登记表。旧连接迟到的 logout
		// 只允许清理"仍归自己所有"的状态——若表里登记的已是新连接，则存档/场景/
		// 在线表/byUID 都归新连接，这里一概不能动：LeaveScene/Unregister 会把
		// **新 actor** 从场景成员表与在线表里踢出去（uid 键相同），别人的屏幕上
		// 新登录的玩家会凭空消失。
		owned := a.State != nil && svc.lookupSession(a.State.UID) == sess
		// 掉线/顶号退战（S4-7，决策 8）：必须在存档之前、byUID 注销之前做——
		// exitPlayerFromFight 要靠 lookupSession 找会话并单独回写该玩家满血蓝/
		// 入战前坐标，其余玩家仍在战斗，不能等整场 FinishFight。
		// 只有属主连接才动战斗状态：旧连接迟到 logout 不得改新连接的战斗。
		if owned {
			if fs := sess.getBattle(); fs != nil {
				svc.Fight().exitPlayerFromFight(fs, a.State.UID, "disconnect")
			}
		}
		// 存档在 handler goroutine 同步完成：actor 此时即将 Close，若绕一圈
		// In/ack 反而拉长窗口，让测试的 TempDir 清理抢在落盘前（已实测）。
		// 运行期的 HP/MP/exp 变更另走 SaveMsg（actor 内落盘），两者不并发。
		// 非属主（顶号旧连接）不存档：新旧 actor 共享同一 *PlayerState，
		// 此时存档会与新连接的 actor goroutine 并发读写同一状态。
		if owned && svc.Cfg != nil {
			// 测试 TempDir 可能在异步 logout 之前就被清理；此时目录不存在，
			// 写进去反而会让 cleanup 报 "directory not empty"。生产环境目录
			// 由启动流程创建，恒存在，故这里跳过是安全的。
			if _, statErr := os.Stat(svc.Cfg.PlayersDir); statErr == nil {
				if err := SavePlayer(svc.Cfg.PlayersDir, a.State.UID, a.State); err != nil {
					log.Printf("logout: 存档失败 uid=%d: %v", a.State.UID, err)
				}
			}
		}
		if owned && svc.World != nil && a.State != nil {
			// 好友下线广播（541）：必须在 Unregister **之前** —— 广播内部要看
			// 自己是否还在在线表里来定 state，且好友可能立刻回查（560）需要看到自己。
			if svc.FriendStatePush != nil {
				svc.FriendStatePush(a.State, false)
			}
			// 先广播离开（需要 uidScene 索引），再删在线表。
			svc.World.LeaveScene(a.State.UID)
			svc.World.Unregister(a.State.UID)
			// 清飞行标记：日志显示 10:47:09 起飞后 10:47:39 直接下线、
			// 从未发 789/793 落地回报，脏标记会一直留着。虽然 uid 重用概率低，
			// 但残留会让该 uid 下次登录后的跟随永久失效，必须清。
			if svc.Teams != nil {
				svc.Teams.ClearFlying(a.State.UID)
			}
		}
		// byUID 注销（S1-3）：只在"表里登记的仍是本连接"时删——同 uid 重登录会
		// 覆盖成新连接，旧连接迟到的 logout 若无条件删，会把新连接从表里踢掉，
		// 之后所有按 uid 的广播都投不出去。
		if owned {
			svc.unregisterSession(a.State.UID, sess)
		}
		// 掉线/顶号退出战斗的钩子（S1-3 先置空；收场/结算/回场由 S4-7 接全）。
		// killTurnTimer 是"测试断链"工具，生产只在战斗已收场时调用：
		// 多人战斗里一个玩家先掉线（战斗仍 Active），若在此永久置位
		// TurnTimerKilled，剩余玩家的回合超时会被一起杀死，整场僵死。
		if fs := sess.getBattle(); fs != nil && owned && (fs.Finishing || !fs.Active) {
			fs.killTurnTimer()
		}
		sess.setBattle(nil)
		a.Close()
		if a.State != nil {
			if owned {
				log.Printf("logout: uid=%d 下线", a.State.UID)
			} else {
				log.Printf("logout: uid=%d 顶号旧连接退出（状态归新连接）", a.State.UID)
			}
		}
	})
}

// popFrame 从 buf 取一帧上行 payload：[4:len][pid][args...]。
// 长度不合法或数据不足时返回 nil，**buf 原样保留**（TCP 会粘包，半包不能吞字节）。
// 等价于 stub_login.py:110 的 pop_frame。
func popFrame(buf *[]byte) []byte {
	if len(*buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32((*buf)[:4]))
	// pop_frame 的下限是 n >= 4（至少装得下 pid），上限 1 MiB
	if n < 4 || n > (1<<20) || len(*buf) < 4+n {
		return nil
	}
	payload := (*buf)[4 : 4+n]
	// **只推进起点，不能原地左移尾部。** 下面这行看似等价但会毁掉 payload：
	//   *buf = append((*buf)[:0], (*buf)[4+n:]...)
	// 它把后续字节覆写进 backing array 的 [0, 4+n)，而 payload 正指向这段内存，
	// 于是"本帧 payload 变成下一帧的密文"。一次 TCP Read 带回多帧时（粘包，重要 4），
	// 除最后一帧外每帧都解成乱码 —— 上行 pid 全变成随机大数。
	// 推进起点后 payload 与剩余 buf 在内存里前后不相交，天然安全；
	// 代价是偶尔多一次 append 扩容，可读性换来正确性。
	*buf = (*buf)[4+n:]
	return payload
}
