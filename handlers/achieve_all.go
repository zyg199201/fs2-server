package handlers

// handlers/achieve_all.go —— 全量成就（501 条）：524/518、523/517、525/520。
//
// 判定采用「读时计算」：先把可直接读取的统计写入 AchieveStats（金钱、好友数），
// 再按 statslimit 遍历全量配置，达成即记 AchieveDone 并推 516。
// 其余 400 余种特殊统计口径保持 0，不达成。

import (
	proto "fs2server/internal/protocol"
	questcfg "fs2server/internal/quest"
	"log"
	"sort"
	"time"

	"fs2server"
	"fs2server/internal/validate"
)

const (
	fnServerAchieveLast = "rpc_server_achieve_last"
	fnClientAchieveLast = "rpc_client_achieve_last"

	// achieveRecentLimit 518「最近获得」返回条数。
	achieveRecentLimit = 7
)

// achieveSyncAll 同步通用统计并按阈值判定达成。
func achieveSyncAll(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil {
		return
	}
	st := a.State
	stats, done := achieveState(a)
	// 1001 金钱：成就配置以「万」为单位（11003 携带金钱到达 10000）。
	stats[1001] = int32(st.Cash / 10000)
	// 1002 好友数。
	stats[1002] = int32(len(st.Friends))

	now := time.Now().Unix()
	for _, c := range questcfg.AchievementConfigs() {
		if c.Stats <= 0 || c.StatsLimit <= 0 || stats[c.Stats] < c.StatsLimit {
			continue
		}
		if _, ok := done[c.ID]; ok {
			continue
		}
		done[c.ID] = now
		sendAchieveFinishFrame(a, cfg, c, stats[c.Stats], now)
	}
}

// sendAchieveFinishFrame 发 516（达成通知）。
func sendAchieveFinishFrame(a *fs2server.PlayerActor, cfg *proto.RpcConfig, c questcfg.AchievementCfg, value int32, finishUnix int64) {
	if cfg == nil {
		return
	}
	fi := cfg.ByName(fnClientAchieveFinish)
	if fi == nil {
		return
	}
	data := map[string]interface{}{
		"achieve": map[string]interface{}{"event": int32(c.ID), "finishtime": int32(finishUnix)},
		"stats":   []interface{}{map[string]interface{}{"event": c.Stats, "value": value}},
	}
	if err := Send(a, cfg, fi.ID, []interface{}{data}); err != nil {
		log.Printf("achieve: 516 发送失败 uid=%d id=%d: %v", a.UID, c.ID, err)
	}
}

// AchieveHandler 处理成就请求：Kind 0=524 last、1=523 get、2=525 progress。
type AchieveHandler struct {
	Cfg  *proto.RpcConfig
	Kind int
}

func (h AchieveHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil || h.Cfg == nil {
		return
	}
	var typ string
	switch h.Kind {
	case 0:
		if !guardArgCount(a, fnServerAchieveLast, args, 0, 0) {
			return
		}
	case 1:
		if !guardArgCount(a, fnServerAchieveGet, args, 3, 3) {
			return
		}
		if _, ok := guardInt32(a, fnServerAchieveGet, args, 0, validate.MinInt32, validate.MaxInt32); !ok {
			return
		}
		var ok bool
		typ, ok = guardString(a, fnServerAchieveGet, args, 1, 64, true)
		if !ok {
			return
		}
		if _, ok := guardInt32(a, fnServerAchieveGet, args, 2, validate.MinInt32, validate.MaxInt32); !ok {
			return
		}
	case 2:
		if !guardArgCount(a, fnServerAchieveProgress, args, 0, 0) {
			return
		}
	default:
		return
	}
	achieveSyncAll(a, h.Cfg)
	switch h.Kind {
	case 0:
		h.sendLast(a)
	case 1:
		if typ == "最近获得" {
			h.sendLast(a)
			return
		}
		h.sendGet(a, typ)
	case 2:
		h.sendProgress(a)
	}
}

// sendLast 发 518：最近完成的成就，按完成时间倒序取前 7 条。
func (h AchieveHandler) sendLast(a *fs2server.PlayerActor) {
	stats, done := achieveState(a)
	rows := make([]questcfg.AchievementCfg, 0, len(done))
	for id := range done {
		if c, ok := questcfg.AchievementByID(id); ok {
			rows = append(rows, *c)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return done[rows[i].ID] > done[rows[j].ID] })
	if len(rows) > achieveRecentLimit {
		rows = rows[:achieveRecentLimit]
	}
	out := make([]interface{}, 0, len(rows))
	for _, c := range rows {
		out = append(out, map[string]interface{}{
			"achieve": map[string]interface{}{"event": int32(c.ID), "finishtime": int32(done[c.ID])},
			"stats":   []interface{}{map[string]interface{}{"event": c.Stats, "value": stats[c.Stats]}},
		})
	}
	fi := h.Cfg.ByName(fnClientAchieveLast)
	if fi == nil {
		log.Printf("achieve: rpc.cfg 缺 %s", fnClientAchieveLast)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, []interface{}{out}); err != nil {
		log.Printf("achieve: 518 发送失败 uid=%d: %v", a.UID, err)
	}
}

// sendGet 发 517（指定分类）+ 522 statslimit。
func (h AchieveHandler) sendGet(a *fs2server.PlayerActor, typ string) {
	stats, done := achieveState(a)
	statsRows := []interface{}{}
	achieveRows := []interface{}{}
	limitRows := []interface{}{}
	point := int32(0)
	for _, c := range questcfg.AchievementConfigs() {
		if typ != "" && c.Category != typ && c.Type != typ {
			continue
		}
		statsRows = append(statsRows, map[string]interface{}{"event": c.Stats, "value": stats[c.Stats]})
		limitRows = append(limitRows, map[string]interface{}{"event": c.Stats, "statslimit": c.StatsLimit})
		if t, ok := done[c.ID]; ok {
			achieveRows = append(achieveRows, map[string]interface{}{"event": int32(c.ID), "finishtime": int32(t)})
			point += c.Point
		}
	}
	fi := h.Cfg.ByName(fnClientAchieveGet)
	if fi == nil {
		log.Printf("achieve: rpc.cfg 缺 %s", fnClientAchieveGet)
		return
	}
	arg := map[string]interface{}{
		"version": achieveDataVersion,
		"type":    typ,
		"stats":   statsRows,
		"achieve": achieveRows,
	}
	if err := Send(a, h.Cfg, fi.ID, []interface{}{int32(a.UID), point, arg}); err != nil {
		log.Printf("achieve: 517 发送失败 uid=%d type=%q: %v", a.UID, typ, err)
	}
	h.sendLimit(a, limitRows)
}

// sendLimit 发 522：客户端按 event 覆盖 statslimit。
func (h AchieveHandler) sendLimit(a *fs2server.PlayerActor, rows []interface{}) {
	fi := h.Cfg.ByName(fnClientUpdateStats)
	if fi == nil {
		return
	}
	if err := Send(a, h.Cfg, fi.ID, []interface{}{rows}); err != nil {
		log.Printf("achieve: 522 发送失败 uid=%d: %v", a.UID, err)
	}
}

// sendProgress 发 520：各分类完成数。
func (h AchieveHandler) sendProgress(a *fs2server.PlayerActor) {
	_, done := achieveState(a)
	total := map[string]int{}
	finished := map[string]int{}
	for _, c := range questcfg.AchievementConfigs() {
		if c.Category == "" {
			continue
		}
		total[c.Category]++
		if _, ok := done[c.ID]; ok {
			finished[c.Category]++
		}
	}
	rows := make([]interface{}, 0, len(total))
	for cat := range total {
		rows = append(rows, map[string]interface{}{"type": cat, "finish_cnt": int32(finished[cat])})
	}
	fi := h.Cfg.ByName(fnClientAchieveProgress)
	if fi == nil {
		log.Printf("achieve: rpc.cfg 缺 %s", fnClientAchieveProgress)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, []interface{}{rows}); err != nil {
		log.Printf("achieve: 520 发送失败 uid=%d: %v", a.UID, err)
	}
}

// RegisterAchieveAllHandlers 注册 524/523/525，覆盖杀劫版本（数据同源 AchieveDone）。
func RegisterAchieveAllHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	if fi := cfg.ByName(fnServerAchieveLast); fi != nil {
		dispatch[fi.ID] = AchieveHandler{Cfg: cfg, Kind: 0}
	} else {
		log.Printf("achieve: rpc.cfg 缺 %s", fnServerAchieveLast)
	}
	if fi := cfg.ByName(fnServerAchieveGet); fi != nil {
		dispatch[fi.ID] = AchieveHandler{Cfg: cfg, Kind: 1}
	}
	if fi := cfg.ByName(fnServerAchieveProgress); fi != nil {
		dispatch[fi.ID] = AchieveHandler{Cfg: cfg, Kind: 2}
	}
}
