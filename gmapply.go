package fs2server

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

// gmapply.go —— GM 所有写操作的统一入口。
//
// 背景：*PlayerState 的 map/slice 由该玩家的 actor goroutine 独占。HTTP 侧直接改
// 在线角色状态会与 actor 并发写，轻则数据错乱重则 fatal error。所以写操作一律：
//   - 在线：消息投进 actor，actor 内执行「备份 → 改 → Normalize → 落盘 → 推帧」，HTTP 等回执；
//   - 离线：atomicWriteLock 内「读档 → 备份 → 改 → Normalize → 存盘 → 回写内存档案表」。
//
// 入口统一做三条守卫（§16，用户已定）：
//   - 战斗中 → errGmInBattle（409）
//   - 危险操作且在线 → errGmNeedOffline（409）
//   - 不允许离线且角色离线 → errGmNeedOnline（409）

// 写路径的哨兵错误。HTTP 层按 errors.Is 翻译成对应 4xx/409。
var (
	errGmInBattle    = errors.New("角色在战斗中，请战后操作")
	errGmNeedOffline = errors.New("该操作要求角色离线，请先下线")
	errGmNeedOnline  = errors.New("该操作要求角色在线")
	errGmBusy        = errors.New("角色繁忙，请重试")
)

// gmApplyTimeout 是在线写的同步等待上限。actor 队列积压时不能把 HTTP 线程挂死。
const gmApplyTimeout = 3 * time.Second

// gmApply 定义一次写操作。
type gmApply struct {
	// UID 目标角色。
	UID uint32
	// Op 审计动作名（如 "set_yuanbao"、"bag_add"、"teleport"）。
	Op string
	// Fn 改状态函数，在 actor goroutine（在线）或锁内（离线）执行。
	// 在线时 a 是目标 actor（可用来查 Rpc 等），离线时 a 为 nil。
	// 只改字段；Normalize 与落盘由 gmApply 统一负责，Fn 里不要自己 SavePlayer。
	Fn func(s *Server, a *PlayerActor, st *PlayerState) error
	// Push 是成功后要刷新的数据域：attr/bag/profile/mail/fly/pet/skill/fabao/home。
	// 仅在线执行；离线写改的是存档，下次登录时全量推，无需会话内推帧。
	Push []string
	// AllowOffline 为 false 时角色离线直接报 errGmNeedOnline。
	AllowOffline bool
	// Danger 为 true 时要求角色离线（§16.2「危险操作必须先手动下线」），在线 409。
	Danger bool
	// Backup 为 true 时写前把当前状态序列化成 <uid>.msgpack.bak_gm_<时间戳>，
	// 路径通过结果回显给前端（离线角色备份的是"即将被改的存档内容"）。
	Backup bool
}

// gmApplyResult 是 GmApply 的响应数据。
type gmApplyResult struct {
	Mode   string `json:"mode"`   // "online" / "offline"
	Backup string `json:"backup"` // 备份文件路径，无备份时为空
	Detail string `json:"detail"` // 结果摘要（如"已给在线角色加元宝 100"）
}

// GmBagDelta 是背包增量的三类变化，对应 365/366/367 三个推送帧。
//
// 在线改背包**只能**走增量推送：ReplayBag 是登录首帧的全量回放，客户端对
// 重复 iItemId 的 rpc_client_item_add 直接拒绝（shajie_entities.go:435），
// 会话内全量回放等于把已有物品"再发一遍"。
type GmBagDelta struct {
	Add []BagStack // 新增堆/实例 → 365
	Upd []BagStack // 数量或格变了 → 366
	Del []uint32   // 被删的实例 id → 367
}

// GmBagDeltaFn 是 main 注入的背包增量推送钩子（handlers 包实现，走 365/366/367）。
type GmBagDeltaFn func(a *PlayerActor, d GmBagDelta)

// DiffBag 对比两次背包状态，分出新增/变更/删除。
// 匹配键是 InstID：普通堆在 add 时会生成实例 id；数量变化只改 Amount。
func DiffBag(before, after []BagStack) (add []BagStack, upd []BagStack, del []uint32) {
	type bInfo struct {
		amount uint32
		slot   int32
	}
	beforeM := map[uint32]bInfo{}
	for _, b := range before {
		beforeM[b.InstID] = bInfo{b.Amount, b.Slot}
	}
	afterM := map[uint32]bInfo{}
	for _, a := range after {
		afterM[a.InstID] = bInfo{a.Amount, a.Slot}
	}
	for _, a := range after {
		prev, ok := beforeM[a.InstID]
		if !ok {
			add = append(add, a)
			continue
		}
		if prev.amount != a.Amount || prev.slot != a.Slot {
			upd = append(upd, a)
		}
	}
	for id := range beforeM {
		if _, ok := afterM[id]; !ok {
			del = append(del, id)
		}
	}
	return
}

// diffGems 对比宝石实例表：新增按 BagStack 形状返回（复用 365 推帧，单颗数量恒为 1），
// 删除返回实例 id（复用 367）。
func diffGems(before map[uint32]string, st *PlayerState) (add []BagStack, del []uint32) {
	if st == nil {
		return nil, nil
	}
	for id, cType := range st.GemItems {
		if _, ok := before[id]; !ok {
			add = append(add, BagStack{InstID: id, CType: cType, Amount: 1, Slot: st.GemSlots[id]})
		}
	}
	for id := range before {
		if _, ok := st.GemItems[id]; !ok {
			del = append(del, id)
		}
	}
	return
}

// gmApplyMsg 是在 actor goroutine 内执行的写操作消息。
type gmApplyMsg struct {
	s               *Server
	x               gmApply
	dir             string
	bagBefore       []BagStack
	gemsBefore      map[uint32]string
	gemsBeforeValid bool
	done            chan error
}

// Apply 在 actor 内执行：备份 → 改 → 归一 → 落盘 → 推帧。panic 在消息层就收住，
// 不让它冒到 actor 的 recover（那会把玩家踢下线）。
func (m *gmApplyMsg) Apply(st *PlayerState, a *PlayerActor) {
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("操作异常（已隔离，不影响角色）: %v", r)
			}
		}()

		s := m.s
		x := m.x
		// 备份必须序列化**当前内存态**（在线时磁盘可能落后）。
		if x.Backup {
			bak, berr := gmBackupState(m.dir, st)
			if berr != nil {
				return berr
			}
			s.gmApplyBackupPath = bak
		}
		if err := x.Fn(s, a, st); err != nil {
			return err
		}
		// 改完必须 Normalize（§5.3 规则 1）：派生字段（Attrs/ExpNext/HPMax…）要重算。
		st.Normalize()
		if err := SavePlayer(m.dir, st.UID, st); err != nil {
			return fmt.Errorf("改动已生效但落盘失败: %w", err)
		}
		// 背包：Fn 改了 BagStacks / GemItems 就自动算增量推给客户端。
		if a != nil && len(x.Push) > 0 && s.GmPushBagFn != nil {
			for _, p := range x.Push {
				if p == "bag" {
					add, upd, del := DiffBag(m.bagBefore, st.BagStacks)
					if m.gemsBeforeValid {
						gAdd, gDel := diffGems(m.gemsBefore, st)
						add = append(add, gAdd...)
						del = append(del, gDel...)
					}
					if len(add) > 0 || len(upd) > 0 || len(del) > 0 {
						s.GmPushBagFn(a, GmBagDelta{Add: add, Upd: upd, Del: del})
					}
					break
				}
			}
		}
		s.GM().gmPushDomains(a, x.Push, x)
		return nil
	}()
	m.done <- err
}

// gmPushDomains 调 main 注入的推帧钩子。钩子为 nil 时跳过（纯测试环境）。
// 必须在 actor goroutine 内调用（它们最终都是给该 actor 的 conn 发帧）。
func (svc *GMService) gmPushDomains(a *PlayerActor, push []string, x gmApply) {
	if a == nil || len(push) == 0 {
		return
	}
	for _, p := range push {
		switch p {
		case "attr":
			if svc.GmPushAttrFn != nil {
				svc.GmPushAttrFn(a)
			}
		case "profile":
			if svc.GmPushProfileFn != nil {
				svc.GmPushProfileFn(a)
			}
		case "mail":
			if svc.GmPushMailFn != nil {
				svc.GmPushMailFn(a)
			}
		case "fly":
			if svc.GmPushFlyFn != nil {
				svc.GmPushFlyFn(a)
			}
		case "pet":
			if svc.GmPushPetFn != nil {
				svc.GmPushPetFn(a)
			}
		case "skill":
			if svc.GmPushSkillFn != nil {
				svc.GmPushSkillFn(a)
			}
		case "fabao":
			if svc.GmPushFabaoFn != nil {
				svc.GmPushFabaoFn(a)
			}
		case "home":
			if svc.GmPushHomeFn != nil {
				svc.GmPushHomeFn(a)
			}
		}
	}
}

// GmApply 执行一次 GM 写操作。返回模式（online/offline）、备份路径与摘要。
func (svc *GMService) GmApply(x gmApply) (gmApplyResult, error) {
	var res gmApplyResult
	if svc.Server == nil || x.UID == 0 {
		return res, errors.New("uid 非法")
	}
	if x.Fn == nil {
		return res, errors.New("操作未实现")
	}
	sess := svc.lookupSession(x.UID)
	online := sess != nil && sess.actor != nil

	// 三条守卫，顺序固定（§5.3 规则 5）。
	if online && svc.IsInBattle(x.UID) {
		svc.gmAuditFail(x, errGmInBattle.Error())
		return res, errGmInBattle
	}
	if x.Danger && online {
		svc.gmAuditFail(x, errGmNeedOffline.Error())
		return res, errGmNeedOffline
	}
	if !x.AllowOffline && !online {
		svc.gmAuditFail(x, errGmNeedOnline.Error())
		return res, errGmNeedOnline
	}

	dir := svc.playersDir()
	if dir == "" {
		return res, errors.New("未配置角色存档目录")
	}

	if online {
		// ── 在线路径：进 actor，HTTP 只等回执 ─────────────────
		// 背包增量：进消息前对快照算 diff（快照本身走深拷贝），actor 内直接推。
		var bagBefore []BagStack
		var gemsBefore map[uint32]string
		gemsBeforeValid := false
		if len(x.Push) > 0 {
			for _, p := range x.Push {
				if p == "bag" {
					if snap, err := svc.GmSnapshot(x.UID, gmSnapshotTimeoutDefault); err == nil && snap != nil {
						bagBefore = append([]BagStack(nil), snap.BagStacks...)
						gemsBefore = map[uint32]string{}
						for k, v := range snap.GemItems {
							gemsBefore[k] = v
						}
						gemsBeforeValid = true
					}
					break
				}
			}
		}
		m := &gmApplyMsg{
			s:               svc.Server,
			x:               x,
			dir:             dir,
			gemsBefore:      gemsBefore,
			gemsBeforeValid: gemsBeforeValid,
			done:            make(chan error, 1),
		}
		// 把算好的背包 diff 塞进 x.Push 之外——用闭包捕获更干净：
		// 直接在 Apply 里做。这里把 before 传进去。
		m.bagBefore = bagBefore
		if !sess.actor.Send(m) {
			svc.gmAuditFail(x, "actor 队列不可用（可能正在下线）")
			return res, errors.New("角色正在下线，请重试")
		}
		select {
		case err := <-m.done:
			if err != nil {
				svc.gmAuditFail(x, err.Error())
				return res, err
			}
			res.Mode = "online"
		case <-time.After(gmApplyTimeout):
			svc.gmAuditFail(x, "超时")
			return res, errGmBusy
		}
	} else {
		// ── 离线路径：优先内存档案表，锁内 读档→改→存档→回写内存档案表 ────────
		// 为什么优先内存：角色"刚下线"时磁盘存档可能落后于内存（登出落盘有延迟），
		// 直接 LoadPlayer 会读到旧值。svc.Players 在 ScanPlayers 与 logout 时已同步，
		// 取它兜底再 LoadPlayer 更稳。
		if err := svc.gmOfflineMutatePreferMem(dir, x.UID, func(st *PlayerState) error {
			if x.Backup {
				bak, berr := gmBackupState(dir, st)
				if berr != nil {
					return berr
				}
				svc.gmApplyBackupPath = bak
			}
			if err := x.Fn(svc.Server, nil, st); err != nil {
				return err
			}
			st.Normalize()
			return nil
		}); err != nil {
			svc.gmAuditFail(x, err.Error())
			return res, err
		}
		res.Mode = "offline"
	}
	res.Backup = svc.gmTakeBackupPath()
	if res.Backup != "" {
		log.Printf("gmapply: uid=%d op=%s 已备份 → %s", x.UID, x.Op, res.Backup)
	}
	svc.gmAuditOK(x, res.Mode)
	return res, nil
}

// gmApplyBackupPath 暂存"本次操作产生的备份路径"（GmApply 单请求内使用，
// 通过包内字段传递避免改函数签名；HTTP 串行场景无并发歧义）。
func (svc *GMService) gmTakeBackupPath() string {
	svc.gmApplyMu.Lock()
	defer svc.gmApplyMu.Unlock()
	p := svc.gmApplyBackupPath
	svc.gmApplyBackupPath = ""
	return p
}

// gmBackupState 把状态序列化到 <uid>.msgpack.bak_gm_<时间戳>。
func gmBackupState(dir string, st *PlayerState) (string, error) {
	b, err := msgpack.Marshal(st)
	if err != nil {
		return "", fmt.Errorf("备份序列化失败: %w", err)
	}
	path := fmt.Sprintf("%s.bak_gm_%s", PlayerPath(dir, st.UID), time.Now().Format("20060102_150405"))
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return "", fmt.Errorf("备份写入失败: %w", err)
	}
	return path, nil
}

// gmOfflineMutatePreferMem 离线写：优先用内存档案表里的状态，取不到再读盘。
//
// 为什么优先内存：角色"刚下线"时磁盘存档可能落后于内存（登出落盘有延迟），
// 直接 LoadPlayer 会读到旧值。s.Players 在 ScanPlayers 与 logout 时已同步，
// 取它兜底再 LoadPlayer 更稳。
//
// 与 gmops.gmOfflineMutate 的区别：那个只读盘（历史行为，保留兼容）；
// 新写路径一律走本函数。
func (svc *GMService) gmOfflineMutatePreferMem(dir string, uid uint32, fn func(st *PlayerState) error) error {
	if dir == "" {
		return errors.New("未配置角色存档目录")
	}
	path := PlayerPath(dir, uid)
	mu := atomicWriteLock(path)
	mu.Lock()
	defer mu.Unlock()

	st := svc.PlayerOf(uid)
	if st == nil {
		var err error
		st, err = LoadPlayer(dir, uid)
		if err != nil {
			return errGmNoTarget
		}
	}
	if err := fn(st); err != nil {
		return err
	}
	if err := SavePlayerLocked(dir, uid, st); err != nil {
		return fmt.Errorf("保存存档失败: %w", err)
	}
	svc.SetPlayer(uid, st)
	return nil
}
