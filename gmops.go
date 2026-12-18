package fs2server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"
)

// gmops.go —— GM 管理后台的角色操作与重置端点。
//
//	POST /api/player/op     {uid, op, value}   op ∈ {add_yuanbao, add_exp}
//	POST /api/player/reset  {uid, op:"reset_newbie"}  仅离线
//
// 在线/离线分流（与 DeliverMail 同一纪律）：
//   - 在线（lookupSession 有 actor）：把"改内存 + 落盘 + 推帧"打包成 Msg 投进
//     该玩家的 actor goroutine（deliverMailMsg 同模式），HTTP goroutine 同步
//     等待结果。改 *PlayerState 只发生在 actor goroutine，无竞态。
//   - 离线：atomicWriteLock 持锁 LoadPlayer → 改 → SavePlayerLocked（读-改-写
//     整周期持锁，防与 logout/SaveMsg 并发落档互相覆盖，TestDeliverMailOffline
//     NoLostUpdate 同款保障）。
//
// add_exp 仅在线：GrantExp 内部要走 session 推升级/经验帧（万兽鼎路由、面板
// 刷新 290/495），没有离线等价物；离线请求直接拒绝。
//
// reset 仅离线：在线角色的内存态会在登出时覆盖存档，改盘毫无意义，直接拒绝。
// 写回前把原存档复制为 <path>.bak_gmreset_<时间戳>（命令行 resetnewbie 不备份，
// 后台操作多一层防手滑），写回后重读校验。

// gmOpRequest 是 POST /api/player/op 的请求体。
type gmOpRequest struct {
	UID   uint32 `json:"uid"`
	Op    string `json:"op"`
	Value uint64 `json:"value"`
}

// gmOpResetRequest 是 POST /api/player/reset 的请求体。
type gmOpResetRequest struct {
	UID uint32 `json:"uid"`
	Op  string `json:"op"`
}

// gmOpResult 是操作端点的统一响应。
type gmOpResult struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// RegisterGmOpsHTTP 把角色操作/重置端点挂到 mux 上（由 RegisterGmHTTP 调用）。
// 与其余 /api 一样经 gmAuthWrap 校验口令。
func (m *GMService) RegisterGmOpsHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/op", m.gmAuthWrap(m.gmHandlePlayerOp))
	mux.HandleFunc("/api/player/reset", m.gmAuthWrap(m.gmHandlePlayerReset))
}

// gmOpWriteJSON 统一响应写出。
func gmOpWriteJSON(w http.ResponseWriter, code int, ok bool, detail string) {
	gmWriteJSON(w, code, gmOpResult{OK: ok, Detail: detail})
}

// gmOpDecode 是 op/reset 两个端点共用的前置校验：POST + JSON-only（CSRF 防
// 护，与 gmHandleSend 同款）+ 请求体解码。失败时已写响应，返回 false。
func gmOpDecode(w http.ResponseWriter, r *http.Request, req interface{}) bool {
	if r.Method != http.MethodPost {
		gmOpWriteJSON(w, http.StatusMethodNotAllowed, false, "仅支持 POST")
		return false
	}
	if ct := r.Header.Get("Content-Type"); ct == "" || !containsJSON(ct) {
		gmOpWriteJSON(w, http.StatusUnsupportedMediaType, false, "Content-Type 须为 application/json")
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "请求体非法: "+err.Error())
		return false
	}
	return true
}

// containsJSON 与 strings.Contains 等价；独立小函数便于单测覆盖 Content-Type
// 带 charset 后缀（application/json; charset=utf-8）的情况。
func containsJSON(ct string) bool {
	for i := 0; i+len("application/json") <= len(ct); i++ {
		if ct[i:i+len("application/json")] == "application/json" {
			return true
		}
	}
	return false
}

// gmDoneMsg 是带完成回执的 actor 消息：Apply 执行完（含落盘）后向 done 回传错误。
type gmDoneMsg interface {
	Msg
	doneChan() chan error
}

// gmOpSync 投递一条带回执的消息进 actor goroutine 并同步等待 Apply 完成。
// Send 失败（actor 已关闭/队列满）返回错误；Apply 内部错误经 done 通道回传。
func gmOpSync(a *PlayerActor, m gmDoneMsg) error {
	if !a.Send(m) {
		return errGmActorClosed
	}
	return <-m.doneChan()
}

// gmAddYuanbaoMsg 在 actor goroutine 里加元宝 + 推属性帧 + 落盘 + 系统提示。
type gmAddYuanbaoMsg struct {
	value uint64
	s     *Server
	sess  *session
	dir   string
	done  chan error
}

func (m gmAddYuanbaoMsg) doneChan() chan error { return m.done }

func (m gmAddYuanbaoMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil {
		m.done <- nil
		return
	}
	before := st.Yuanbao
	st.Yuanbao += m.value
	// escort.go:699 同款：pid495 IAttribute 推客户端元宝数字实时刷新。
	m.s.sendPacket(m.sess, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
	if m.s.SystemTip != nil {
		m.s.SystemTip(a, fmt.Sprintf("GM 加元宝 %d（%d → %d）", m.value, before, st.Yuanbao))
	}
	// 与 SaveMsg 同口径：在 actor goroutine 内落盘（SavePlayer 自持写锁）。
	if err := SavePlayer(m.dir, st.UID, st); err != nil {
		log.Printf("gmops: uid=%d 加元宝落盘失败（内存已生效）: %v", st.UID, err)
		m.done <- fmt.Errorf("内存已加元宝但落盘失败: %w", err)
		return
	}
	log.Printf("gmops: uid=%d 加元宝 %d→%d（在线）", st.UID, before, st.Yuanbao)
	m.done <- nil
}

// gmAddExpMsg 在 actor goroutine 里加经验（GrantExp 需 session 推升级帧）+ 落盘。
type gmAddExpMsg struct {
	value uint32
	s     *Server
	sess  *session
	dir   string
	done  chan error
}

func (m gmAddExpMsg) doneChan() chan error { return m.done }

func (m gmAddExpMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil {
		m.done <- nil
		return
	}
	before := st.Level
	GrantExp(m.sess, m.value)
	if m.s.SystemTip != nil {
		m.s.SystemTip(a, fmt.Sprintf("GM 加经验 %d", m.value))
	}
	if err := SavePlayer(m.dir, st.UID, st); err != nil {
		log.Printf("gmops: uid=%d 加经验落盘失败（内存已生效）: %v", st.UID, err)
		m.done <- fmt.Errorf("内存已加经验但落盘失败: %w", err)
		return
	}
	log.Printf("gmops: uid=%d 加经验 %d（等级 %d→%d）", st.UID, m.value, before, st.Level)
	m.done <- nil
}

// gmHandlePlayerOp POST /api/player/op —— 加元宝 / 加经验。
// gmHandlePlayerOp POST /api/player/op —— 属性写操作，统一走 gmApply（§5.1）。
//
// op ∈ {add_yuanbao, set_yuanbao, add_cash, set_cash, add_exp, set_exp, set_level}。
// 在线/离线分流、战斗守卫、审计全部由 GmApply 兜住，这里只定义各 op 的改状态函数。
func (m *GMService) gmHandlePlayerOp(w http.ResponseWriter, r *http.Request) {
	var req gmOpRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	// 加法类操作 value 必须 > 0；set 类允许 0（如 set_yuanbao 0 = 清零）。
	isAdd := req.Op == "add_yuanbao" || req.Op == "add_cash" || req.Op == "add_exp"
	if isAdd && req.Value == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "value 必须 > 0")
		return
	}
	if req.Op == "set_level" && (req.Value == 0 || req.Value > uint64(MaxLevel)) {
		gmOpWriteJSON(w, http.StatusBadRequest, false, fmt.Sprintf("set_level 取值 1..%d", MaxLevel))
		return
	}
	if req.Op == "add_exp" && req.Value > 0xffffffff {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "经验单次上限 4294967295")
		return
	}
	if req.Op == "add_yuanbao" && req.Value > 0x7fffffff {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "元宝单次上限 2147483647（客户端属性帧是 int32）")
		return
	}

	val := req.Value
	// 在线改状态函数里推帧需要 session；入口先查好传进去（lookupSession 是并发安全读）。
	sessForPush := m.lookupSession(req.UID)
	switch req.Op {
	case "add_yuanbao":
		// 在线推 495 属性帧让元宝数字实时刷新（escort.go 同款）；离线下次登录自然生效。
		res, err := m.GmApply(gmApply{
			UID: req.UID, Op: "add_yuanbao", AllowOffline: true, Push: []string{"attr"},
			Fn: func(_ *Server, a *PlayerActor, st *PlayerState) error {
				before := st.Yuanbao
				st.Yuanbao += val
				if a != nil {
					m.sendPacket(sessForPush, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
					if m.SystemTip != nil {
						m.SystemTip(a, fmt.Sprintf("GM 加元宝 %d（%d → %d）", val, before, st.Yuanbao))
					}
				}
				return nil
			},
		})
		m.gmOpRespond(w, res, err, fmt.Sprintf("已加元宝 %d", val))

	case "set_yuanbao":
		res, err := m.GmApply(gmApply{
			UID: req.UID, Op: "set_yuanbao", AllowOffline: true, Push: []string{"attr"},
			Fn: func(_ *Server, a *PlayerActor, st *PlayerState) error {
				old := st.Yuanbao
				st.Yuanbao = val
				if a != nil {
					m.sendPacket(sessForPush, BuildIAttribute([][2]int32{{propIYuanBao, int32(val)}}))
					if m.SystemTip != nil {
						m.SystemTip(a, fmt.Sprintf("GM 设元宝 %d（原 %d）", val, old))
					}
				}
				return nil
			},
		})
		m.gmOpRespond(w, res, err, fmt.Sprintf("已设元宝 %d", val))

	case "add_cash", "set_cash":
		setting := req.Op == "set_cash"
		res, err := m.GmApply(gmApply{
			UID: req.UID, Op: req.Op, AllowOffline: true, Push: []string{"attr"},
			Fn: func(_ *Server, a *PlayerActor, st *PlayerState) error {
				verb := "加"
				if setting {
					verb = "设"
				}
				if setting {
					st.Cash = val
				} else {
					st.Cash += val
				}
				if a != nil {
					m.sendPacket(sessForPush, BuildIAttribute(CharAttributes(st)))
					if m.SystemTip != nil {
						m.SystemTip(a, fmt.Sprintf("GM %s金币 %d（现 %d）", verb, val, st.Cash))
					}
				}
				return nil
			},
		})
		m.gmOpRespond(w, res, err, fmt.Sprintf("已%s金币 %d", "加", val))

	case "add_exp":
		// §5.5：经验离线写 ✅（ApplyExpGain 是纯运算，推帧部分在线才做）。
		res, err := m.GmApply(gmApply{
			UID: req.UID, Op: "add_exp", AllowOffline: true, Push: []string{"attr", "profile"},
			Fn: func(_ *Server, a *PlayerActor, st *PlayerState) error {
				levels := ApplyExpGain(st, uint32(val))
				if a != nil {
					if m.SystemTip != nil {
						m.SystemTip(a, fmt.Sprintf("GM 加经验 %d（升 %d 级）", val, levels))
					}
					// 在线补推升级面板帧（与 GrantExp 同一口径，离线不需要）。
					m.sendPacket(sessForPush, BuildIAttribute(CharAttributes(st)))
				}
				return nil
			},
		})
		m.gmOpRespond(w, res, err, fmt.Sprintf("已加经验 %d", val))

	case "set_exp":
		res, err := m.GmApply(gmApply{
			UID: req.UID, Op: "set_exp", AllowOffline: true, Push: []string{"attr", "profile"},
			Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
				// 直接设定经验值（不动等级）：先按当前等级校正门槛再写入，
				// 若设得比门槛高，Normalize 后下次 GrantExp 时自然升级。
				st.ExpNext = ExpNextForLevel(st.Level)
				st.Exp = uint32(val)
				return nil
			},
		})
		m.gmOpRespond(w, res, err, fmt.Sprintf("已设经验 %d", val))

	case "set_level":
		res, err := m.GmApply(gmApply{
			UID: req.UID, Op: "set_level", AllowOffline: true, Push: []string{"attr", "profile"},
			Fn: func(_ *Server, a *PlayerActor, st *PlayerState) error {
				if err := gmSetLevel(st, uint32(val)); err != nil {
					return err
				}
				if a != nil {
					m.sendPacket(sessForPush, BuildIAttribute(CharAttributes(st)))
				}
				return nil
			},
		})
		m.gmOpRespond(w, res, err, fmt.Sprintf("已设等级 %d", val))

	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 add_yuanbao / set_yuanbao / add_cash / set_cash / add_exp / set_exp / set_level）")
	}
}

// gmSetLevel 设定绝对等级：重算门槛/派生属性/HP/MP，清掉超额经验。
// 只能降不能"跳级成长"——成长属性按等级差一次性补齐（与连升多级等价）。
func gmSetLevel(st *PlayerState, newLevel uint32) error {
	if newLevel < 1 {
		return errors.New("等级至少 1")
	}
	if newLevel > MaxLevel {
		return fmt.Errorf("等级上限 %d", MaxLevel)
	}
	if newLevel == st.Level {
		return nil
	}
	// 先把当前等级成长补到"满"（若当前 Attrs 缺失则按 LevelAttrs 兜底）。
	if st.Attrs == nil {
		st.Attrs = map[string]uint64{}
	}
	if newLevel > st.Level {
		for lvl := st.Level; lvl < newLevel; lvl++ {
			growLevelAttrs(st)
		}
	} else {
		// 降等级：属性按新等级档位整体重算（成长键直接覆盖，暴击键保留）。
		for k, v := range LevelAttrs(newLevel) {
			if !levelCritAttrKeys[k] && !levelSyncedAttrKeys[k] {
				st.Attrs[k] = v
			}
		}
	}
	st.Level = newLevel
	EnsureCombatBaseCrit(st)
	st.Exp = 0
	st.ExpNext = ExpNextForLevel(newLevel)
	st.HPMax = LevelHPMax(newLevel)
	st.MPMax = LevelMPMax(newLevel)
	st.HP = st.HPMax
	st.MP = st.MPMax
	return nil
}

// gmOpRespond 统一响应：成功带 mode，失败按错误语义给中文说明。
func (m *GMService) gmOpRespond(w http.ResponseWriter, res gmApplyResult, err error, okDetail string) {
	if err != nil {
		switch {
		case errors.Is(err, errGmInBattle):
			gmOpWriteJSON(w, http.StatusConflict, false, errGmInBattle.Error())
		case errors.Is(err, errGmNeedOffline):
			gmOpWriteJSON(w, http.StatusConflict, false, errGmNeedOffline.Error())
		case errors.Is(err, errGmNeedOnline):
			gmOpWriteJSON(w, http.StatusBadRequest, false, errGmNeedOnline.Error())
		case errors.Is(err, errGmBusy):
			gmOpWriteJSON(w, http.StatusServiceUnavailable, false, errGmBusy.Error())
		case errors.Is(err, errGmNoSummon):
			gmOpWriteJSON(w, http.StatusBadRequest, false, errGmNoSummon.Error())
		case errors.Is(err, errGmNeidanNotFound):
			gmOpWriteJSON(w, http.StatusBadRequest, false, errGmNeidanNotFound.Error())
		case errors.Is(err, errGmFabaoNotFound):
			gmOpWriteJSON(w, http.StatusBadRequest, false, errGmFabaoNotFound.Error())
		case errors.Is(err, errGmBagNotFound), errors.Is(err, errGmBagWorn):
			gmOpWriteJSON(w, http.StatusBadRequest, false, err.Error())
		case errors.Is(err, errGmSkillNotLearned):
			gmOpWriteJSON(w, http.StatusBadRequest, false, errGmSkillNotLearned.Error())
		default:
			gmOpWriteJSON(w, http.StatusInternalServerError, false, err.Error())
		}
		return
	}
	gmOpWriteJSON(w, http.StatusOK, true, okDetail+"（"+res.Mode+"）")
}

// gmOfflineMutate 离线读-改-写：整个周期持 atomicWriteLock（与 SavePlayer 同
// 一把锁），fn 在锁内修改 *PlayerState。角色不存在返回错误。
//
// 关键：落盘后必须把新状态塞回内存档案表 s.Players（SetPlayer）。登录
// （login.go pidLogin）走 s.PlayerOf 内存表且**不回落磁盘**——启动时
// ScanPlayers 已把全部存档载入内存；只改磁盘的话，下次登录拿到的仍是
// 旧内存态，改动会被原样覆盖回盘（gmops 重置"没效果"事故的根因）。
func (m *GMService) gmOfflineMutate(dir string, uid uint32, fn func(st *PlayerState) error) error {
	if dir == "" {
		return errGmNoPlayersDir
	}
	path := PlayerPath(dir, uid)
	mu := atomicWriteLock(path)
	mu.Lock()
	defer mu.Unlock()
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		return errGmNoTarget
	}
	if err := fn(st); err != nil {
		return err
	}
	if err := SavePlayerLocked(dir, uid, st); err != nil {
		return fmt.Errorf("保存存档失败: %w", err)
	}
	m.SetPlayer(uid, st)
	return nil
}

// gmHandlePlayerReset POST /api/player/reset —— 重置序章（仅离线）。
func (m *GMService) gmHandlePlayerReset(w http.ResponseWriter, r *http.Request) {
	var req gmOpResetRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	if req.Op != "reset_newbie" {
		m.gmAuditFail(gmApply{UID: req.UID, Op: "reset_newbie"}, "未知重置类型: "+req.Op)
		gmOpWriteJSON(w, http.StatusBadRequest, false, "未知重置类型: "+req.Op+"（目前仅支持 reset_newbie）")
		return
	}
	auditX := gmApply{UID: req.UID, Op: "reset_newbie"}
	// 在线直接拒绝：内存态会在登出时覆盖存档，改盘会被冲掉。
	if sess := m.lookupSession(req.UID); sess != nil {
		m.gmAuditFail(auditX, errGmNeedOffline.Error())
		gmOpWriteJSON(w, http.StatusConflict, false, "角色在线，请先下线再重置")
		return
	}
	dir := m.playersDir()
	if dir == "" {
		m.gmAuditFail(auditX, errGmNoPlayersDir.Error())
		gmOpWriteJSON(w, http.StatusInternalServerError, false, "未配置角色存档目录")
		return
	}

	path := PlayerPath(dir, req.UID)
	mu := atomicWriteLock(path)
	mu.Lock()
	defer mu.Unlock()

	st, err := LoadPlayer(dir, req.UID)
	if err != nil {
		m.gmAuditFail(auditX, errGmNoTarget.Error())
		gmOpWriteJSON(w, http.StatusNotFound, false, "目标角色不存在（uid="+fmt.Sprint(req.UID)+"）")
		return
	}

	// 防手滑备份：命令行工具不备份，后台操作多一层。
	if raw, err := os.ReadFile(path); err == nil {
		bak := fmt.Sprintf("%s.bak_gmreset_%s", path, time.Now().Format("20060102_150405"))
		if err := os.WriteFile(bak, raw, 0644); err != nil {
			log.Printf("gmops: uid=%d 备份存档失败（继续重置）: %v", req.UID, err)
		} else {
			log.Printf("gmops: uid=%d 已备份存档 → %s", req.UID, bak)
		}
	}

	oldStage := st.NewbieStage
	st.NewbieStage = 0
	st.NewbieStep = 0
	st.NewbieCount = 0
	st.NewbieKillMask = 0 // 击杀位图不清会让重刷的蛇全被"已击杀"过滤掉（2026-12-11 事故）
	st.NewbieAmbushAcc = 0
	st.NewbieAmbushX, st.NewbieAmbushY = 0, 0
	st.NewbieQuizWrong = 0
	st.SceneID = 1001
	st.PosX = 148
	st.PosY = 210
	if err := SavePlayerLocked(dir, req.UID, st); err != nil {
		m.gmAuditFail(auditX, "保存存档失败: "+err.Error())
		gmOpWriteJSON(w, http.StatusInternalServerError, false, "保存存档失败: "+err.Error())
		return
	}

	// 写后重读校验：确认重置已落盘（同时缩小"判定离线→写盘完成"竞态窗口的
	// 排障成本——校验失败说明有并发写入，报错让操作者检查）。
	if st2, err := LoadPlayer(dir, req.UID); err != nil || st2.NewbieStage != 0 || st2.SceneID != 1001 {
		m.gmAuditFail(auditX, "重置写入后校验未通过")
		gmOpWriteJSON(w, http.StatusInternalServerError, false, "重置写入后校验未通过，请检查存档（可能存在并发写入）")
		return
	}
	// 同步内存档案表（关键！）：登录走 m.PlayerOf 内存表且不回落磁盘，只改
	// 磁盘的话下次登录仍是旧内存态（NewbieStage 原值），改动随即被登录后的
	// SaveMsg 覆盖回盘——gmops 重置"没效果"事故的根因。SetPlayer 覆盖为
	// 重置后的新指针，之后登录拿到的一定是重置态。
	m.SetPlayer(req.UID, st)

	log.Printf("gmops: uid=%d 重置序章 NewbieStage %d→0", req.UID, oldStage)
	m.gmAuditOK(auditX, "offline")
	gmOpWriteJSON(w, http.StatusOK, true,
		fmt.Sprintf("序章已重置（原环号 %d），角色将回到 1001 场景 (148,210)。重置期间请勿登录该角色。", oldStage))
}

// gmops 错误（中文可读，直接透出给前端展示）。
var (
	errGmNoTarget       = fmtError("目标角色不存在")
	errGmNoPlayersDir   = fmtError("未配置角色存档目录")
	errGmActorClosed    = fmtError("目标玩家处理队列不可用（可能刚下线），请重试")
	errGmActorQueueFull = fmtError("目标玩家处理队列已满，请稍后重试")
)

// fmtError 生成一个 error（保持中文文案直达响应）。
func fmtError(msg string) error { return &gmOpError{msg: msg} }

type gmOpError struct{ msg string }

func (e *gmOpError) Error() string { return e.msg }
