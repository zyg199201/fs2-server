package fs2server

// home_state.go —— 家园（洞府）数据模型、迁移与惰性结算。
//
// 设计要点：
//   - 所有耗时玩法（建造/研究/种植/妖仆繁衍）只记录完成时间，读时惰性结算；
//   - 登录 Normalize 时补齐离线进度，扫描器只负责发现已完成并推送；
//   - 业务校验一律在写入前完成，失败不产生半扣/半发放。

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 家园计时任务类型。
const (
	HomeTaskBuild    = "build"
	HomeTaskResearch = "research"
	HomeTaskPlant    = "plant"
	HomeTaskBreed    = "breed"
)

// HomeBuilding 一座已放置的建筑或灵材地块。
type HomeBuilding struct {
	ID       uint32
	Type     string // B001 / L011 ...
	ZoneID   int32
	X        int32
	Y        int32
	Dir      int32
	State    int32 // 0 正常，1 建造中
	FinishAt int64 // 仅 State=1 有效（unix 秒）
}

// HomeTask 挂在建筑上的计时任务。
type HomeTask struct {
	Kind         string // build / research / plant / breed
	BuildingID   uint32
	BuildingType string
	Research     string // Bxxx / Sxxx / Lxxx / Yxxx
	StartAt      int64
	FinishAt     int64
	CycleSec     int64
	Ripe         bool // 仅 plant：已成熟（避免重复推送）
	// TargetID 仅 fabao（温养）/summon（训练）使用：被温养/训练的目标实例 id。
	TargetID uint32
	// AwardType 仅 summon 使用：1=经验 2=亲密度。
	AwardType int32
	// 元宝加速每日次数：按任务（项目）独立计数，北京时间跨天惰性重置。
	AccelDay  string
	AccelUsed int32
}

// HomeData 家园存档数据（挂到 PlayerState.Home）。
type HomeData struct {
	Grade       int32
	Exp         int64
	Name        string
	Lingqi      int64
	LingqiMax   int64
	LingqiDay   string // 最近灵气恢复日期（北京时间）
	TodayGather int32
	Servants    int32
	ServantCap  int32
	Buildings   []HomeBuilding
	Tasks       []HomeTask
	Learned     []string
	NextBuildID uint32
	Events      []string
	// DianhuaCount 灵物地块当日被他人点化的次数（建筑 id → 当日次数），
	// 每日上限见 home_rules.dianhua_daily_limit。DianhuaDay 是最近点化日期（北京时间），
	// 跨天惰性清零。msgpack 按字段名编码，老档缺字段读出来是 nil，NormalizeHome 惰性建表。
	DianhuaCount map[uint32]int32
	DianhuaDay   string
	// Comments 是来访者给本家园的留言评分（庭院留言 1185/1204，§14）。
	// 追加不覆盖、上限 home_comment_cap 条（超出挤最旧）；msgpack 按字段名编码，
	// 老档缺字段读出来是 nil，HomeAddComment 直接 append 即可。
	Comments []HomeComment
}

// HomeComment 庭院留言条目，字段与 rpc.cfg 的 home_comment_t 一一对应。
type HomeComment struct {
	Name    string
	UID     uint32
	Count   int32
	Comment string
	Time    int32
}

// HomeChange 一次结算产生的变化（供扫描器按类型推送）。
type HomeChange struct {
	Kind         string
	BuildingID   uint32
	BuildingType string
	Research     string
	TargetID     uint32 // fabao_exp：被温养的法宝实例 id
	LevelUp      bool   // summon_exp：本次结算是否升级
}

// NormalizeHome 初始化/迁移家园数据，并结算离线进度。配置未加载时 no-op。
func (st *PlayerState) NormalizeHome() {
	if st == nil || HomeRule() == nil {
		return
	}
	rules := HomeRule()
	h := &st.Home
	today := activityToday()
	if h.LingqiDay == "" {
		// 全新家园：一次写入初始值。
		h.Lingqi = rules.InitialLingqi
		h.LingqiMax = rules.LingqiMax
		h.Servants = rules.InitialServants
		h.ServantCap = rules.ServantCap
		h.Grade = 1
		h.LingqiDay = today
	}
	if h.Name == "" {
		h.Name = st.Name + "的家园"
	}
	if h.Grade < 1 {
		h.Grade = 1
	}
	if max := HomeGradeMax(); max > 0 && h.Grade > max {
		h.Grade = max
	}
	if h.LingqiMax <= 0 {
		h.LingqiMax = rules.LingqiMax
	}
	if h.ServantCap <= 0 {
		h.ServantCap = rules.ServantCap
	}
	// 妖仆上限 = 基础上限 + 已学“妖仆上限科技”的最高档增量。
	h.ServantCap = rules.ServantCap + st.HomeServantCapBonus()
	if h.Lingqi > h.LingqiMax {
		h.Lingqi = h.LingqiMax
	}
	if h.LingqiDay != today {
		// 每日灵气 = 基础恢复 + 已学“灵气生成科技”的累加值。
		h.Lingqi += rules.LingqiRecoverDay + st.HomeLingqiPerDay()
		if h.Lingqi > h.LingqiMax {
			h.Lingqi = h.LingqiMax
		}
		h.LingqiDay = today
		h.TodayGather = 0
	}
	// §12 点化次数按日计：跨天清零（Dianhua 内亦有惰性兜底，双保险）。
	if h.DianhuaCount == nil {
		h.DianhuaCount = map[uint32]int32{}
	}
	if h.DianhuaDay != today {
		h.DianhuaCount = map[uint32]int32{}
		h.DianhuaDay = today
	}
	if h.NextBuildID == 0 {
		h.NextBuildID = 1
	}
	st.cleanHomeData()
	st.SettleHome(time.Now().Unix())
}

// cleanHomeData 清理非法建筑与任务（未知类型/重复 ID/越界 zone），不阻塞登录。
func (st *PlayerState) cleanHomeData() {
	rules := HomeRule()
	if rules == nil {
		return
	}
	seen := map[uint32]bool{}
	kept := st.Home.Buildings[:0]
	for _, b := range st.Home.Buildings {
		if b.ID == 0 || seen[b.ID] || !homeZoneValid(b.ZoneID) {
			continue
		}
		if !st.homeKnownBuilding(b.Type) {
			continue
		}
		seen[b.ID] = true
		kept = append(kept, b)
		if b.ID >= st.Home.NextBuildID {
			st.Home.NextBuildID = b.ID + 1
		}
	}
	st.Home.Buildings = kept

	taskKept := st.Home.Tasks[:0]
	for _, t := range st.Home.Tasks {
		if !seen[t.BuildingID] {
			continue
		}
		taskKept = append(taskKept, t)
	}
	st.Home.Tasks = taskKept

	// 去重已学科技。
	if len(st.Home.Learned) > 1 {
		seenTech := map[string]bool{}
		out := st.Home.Learned[:0]
		for _, s := range st.Home.Learned {
			if s == "" || seenTech[s] {
				continue
			}
			seenTech[s] = true
			out = append(out, s)
		}
		st.Home.Learned = out
	}
}

func (st *PlayerState) homeKnownBuilding(typeID string) bool {
	if strings.HasPrefix(typeID, "L") {
		_, ok := HomeLingcai(typeID)
		return ok
	}
	_, ok := HomeConstruct(typeID)
	return ok
}

// homeBuilding 按 id 查建筑。
func (st *PlayerState) homeBuilding(id uint32) *HomeBuilding {
	for i := range st.Home.Buildings {
		if st.Home.Buildings[i].ID == id {
			return &st.Home.Buildings[i]
		}
	}
	return nil
}

// homeTask 按建筑与类型查任务。
func (st *PlayerState) homeTask(buildingID uint32, kind string) *HomeTask {
	for i := range st.Home.Tasks {
		if st.Home.Tasks[i].BuildingID == buildingID && st.Home.Tasks[i].Kind == kind {
			return &st.Home.Tasks[i]
		}
	}
	return nil
}

// HomeBuildingByID 按 id 查询建筑（handler 用）。
func (st *PlayerState) HomeBuildingByID(id uint32) *HomeBuilding {
	return st.homeBuilding(id)
}

// HomeTaskOf 按建筑与类型查询任务（handler 用）。
func (st *PlayerState) HomeTaskOf(buildingID uint32, kind string) *HomeTask {
	return st.homeTask(buildingID, kind)
}

// HomeTaskByResearch 按建筑 + 客户端 research key 查询任务（加速用）。
func (st *PlayerState) HomeTaskByResearch(buildingID uint32, research string) *HomeTask {
	for i := range st.Home.Tasks {
		if st.Home.Tasks[i].BuildingID == buildingID && st.Home.Tasks[i].Research == research {
			return &st.Home.Tasks[i]
		}
	}
	return nil
}

// HomeAccelQuick 返回任务对应的元宝加速公式（客户端 yb_quick）。
func (st *PlayerState) HomeAccelQuick(t *HomeTask) string {
	if t == nil {
		return ""
	}
	switch t.Kind {
	case HomeTaskBuild:
		if r, ok := HomeConstruct(t.BuildingType); ok {
			return r.YbQuick
		}
	case HomeTaskResearch:
		if r, ok := HomeResearch(t.Research); ok {
			return r.YbQuick
		}
	case HomeTaskPlant:
		if r, ok := HomeLingcai(t.BuildingType); ok {
			return r.YbQuick
		}
	case HomeTaskBreed:
		return HomeYaopuQuick(t.Research)
	case HomeTaskFabao:
		// 温养按小时估价：1 元宝/小时（向上取整），与建造/研究同走 1197。
		return `env["time"]/3600`
	case HomeTaskSummon:
		return `env["time"]/3600`
	}
	return ""
}

var homeAccelFormulaRe = regexp.MustCompile(`env\["time"\](.*)`)

// homeAccelPrice 解析 yb_quick（如 env["time"]/360/1.5），按剩余秒数算元宝。
func homeAccelPrice(quick string, remaining int64) int64 {
	if remaining <= 0 {
		return 0
	}
	m := homeAccelFormulaRe.FindStringSubmatch(quick)
	if len(m) != 2 {
		return 0
	}
	divisor := 1.0
	for _, part := range strings.Split(m[1], "/") {
		if f, err := strconv.ParseFloat(strings.TrimSpace(part), 64); err == nil && f > 0 {
			divisor *= f
		}
	}
	if divisor <= 0 {
		return 0
	}
	p := int64(math.Ceil(float64(remaining) / divisor))
	if p < 1 {
		p = 1
	}
	return p
}

// HomeAccelPrice 计算某任务当前加速价格（元宝）；无法加速返回 0。
// 研究任务（S 科技）按需求的 1/10 计价（向上取整）。
func (st *PlayerState) HomeAccelPrice(t *HomeTask, now int64) int64 {
	if t == nil {
		return 0
	}
	p := homeAccelPrice(st.HomeAccelQuick(t), t.FinishAt-now)
	if t.Kind == HomeTaskResearch && p > 0 {
		p = (p + 9) / 10
		if p < 1 {
			p = 1
		}
	}
	return p
}

// HomeTaskAccelRemaining 返回该任务（项目）今日剩余加速次数；跨天时惰性重置。
func (st *PlayerState) HomeTaskAccelRemaining(t *HomeTask) int32 {
	if t == nil {
		return 0
	}
	limit := int32(0)
	if r := HomeRule(); r != nil {
		limit = r.AccelDailyLimit
	}
	today := activityToday()
	if t.AccelDay != today {
		t.AccelDay = today
		t.AccelUsed = 0
	}
	left := limit - t.AccelUsed
	if left < 0 {
		left = 0
	}
	return left
}

// HomeAddAccelUse 记录该任务（项目）的一次加速。
func (st *PlayerState) HomeAddAccelUse(t *HomeTask) {
	if t == nil {
		return
	}
	st.HomeTaskAccelRemaining(t)
	t.AccelUsed++
}

// HomeLearned 判断科技是否已学。
func (st *PlayerState) HomeLearned(sid string) bool {
	for _, s := range st.Home.Learned {
		if s == sid {
			return true
		}
	}
	return false
}

func (st *PlayerState) homeLearn(sid string) {
	if sid == "" || st.HomeLearned(sid) {
		return
	}
	st.Home.Learned = append(st.Home.Learned, sid)
}

// SettleHome 结算所有到期任务；幂等（plant 用 Ripe 标记防重复）。
func (st *PlayerState) SettleHome(now int64) []HomeChange {
	rules := HomeRule()
	if st == nil || rules == nil {
		return nil
	}
	var changes []HomeChange
	kept := st.Home.Tasks[:0]
	for _, t := range st.Home.Tasks {
		if now < t.FinishAt {
			kept = append(kept, t)
			continue
		}
		switch t.Kind {
		case HomeTaskBuild:
			if b := st.homeBuilding(t.BuildingID); b != nil {
				b.State = 0
			}
			st.Home.Exp += rules.BuildExp
			changes = append(changes, HomeChange{Kind: t.Kind, BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research})
			// 建筑建成后的衍生任务。
			cap := st.HomeEffectiveServantCap()
			if y := HomeServantYForHouse(t.BuildingType); y != "" &&
				st.Home.Servants < cap && st.homeTask(t.BuildingID, HomeTaskBreed) == nil {
				kept = append(kept, HomeTask{
					Kind: HomeTaskBreed, BuildingID: t.BuildingID, BuildingType: t.BuildingType,
					Research: y, StartAt: now, FinishAt: now + homeScaleDuration(rules.ServantCycleSec, st.HomeBreedSpeedPct()), CycleSec: rules.ServantCycleSec,
				})
			}
			if strings.HasPrefix(t.BuildingType, "L") {
				kept = append(kept, HomeTask{
					Kind: HomeTaskPlant, BuildingID: t.BuildingID, BuildingType: t.BuildingType,
					Research: t.BuildingType, StartAt: now, FinishAt: now + homeScaleDuration(rules.PlantGrowSec, st.HomePlantSpeedPct()),
				})
			}
		case HomeTaskResearch:
			st.homeLearn(t.Research)
			st.Home.Exp += rules.ResearchExp
			changes = append(changes, HomeChange{Kind: t.Kind, BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research})
		case HomeTaskBreed:
			cap := st.HomeEffectiveServantCap()
			if st.Home.Servants < cap {
				st.Home.Servants++
				changes = append(changes, HomeChange{Kind: t.Kind, BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research})
			}
			if st.Home.Servants < cap {
				t.StartAt = now
				t.FinishAt += homeScaleDuration(t.CycleSec, st.HomeBreedSpeedPct())
				kept = append(kept, t)
			}
		case HomeTaskPlant:
			if !t.Ripe {
				t.Ripe = true
				changes = append(changes, HomeChange{Kind: "plant_ripe", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research})
			}
			kept = append(kept, t)
		case HomeTaskFabao:
			// 每小时：扣家园灵气、给被温养法宝加经验并续期。
			// 法宝不存在/满级/灵气不足时任务到此结束（不续期）。
			var fabao *FabaoInstance
			for i := range st.FabaoList {
				if st.FabaoList[i].FabaoID == t.TargetID {
					fabao = &st.FabaoList[i]
					break
				}
			}
			cfg, ok := HomeFabaoWarmBuildingOf(t.BuildingType)
			if fabao == nil || !ok || st.Home.Lingqi < cfg.HourLingqi {
				changes = append(changes, HomeChange{Kind: "fabao_stop", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research, TargetID: t.TargetID})
				continue
			}
			if max := FabaoMaxGrade(); max > 0 && fabao.Grade >= max {
				changes = append(changes, HomeChange{Kind: "fabao_stop", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research, TargetID: t.TargetID})
				continue
			}
			st.Home.Lingqi -= cfg.HourLingqi
			FabaoAddExp(fabao, cfg.HourExp)
			changes = append(changes, HomeChange{Kind: "fabao_exp", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research, TargetID: t.TargetID})
			t.StartAt = now
			t.FinishAt = now + FabaoWarmCycleSec
			kept = append(kept, t)
		case HomeTaskSummon:
			// 每小时：扣灵气、给灵兽加经验或亲密度并续期；灵气不足/灵兽不存在则停止。
			var summon *SummonInstance
			for i := range st.Summons {
				if st.Summons[i].SummonID == t.TargetID {
					summon = &st.Summons[i]
					break
				}
			}
			cfg, ok := HomeSummonTrainCfgOf(t.BuildingType)
			if summon == nil || !ok || st.Home.Lingqi < cfg.HourLingqi {
				changes = append(changes, HomeChange{Kind: "summon_stop", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research, TargetID: t.TargetID})
				continue
			}
			st.Home.Lingqi -= cfg.HourLingqi
			if t.AwardType == SummonAwardQinmi {
				summon.Qinmi += uint32(cfg.QinmiPerHour)
				changes = append(changes, HomeChange{Kind: "summon_qinmi", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research, TargetID: t.TargetID})
			} else {
				before := summon.Grade
				if left := SummonGainExp(summon, uint32(cfg.HourExp)); left > 0 {
					StoreSummonGourd(st, SummonGourdExpType, left)
				}
				changes = append(changes, HomeChange{Kind: "summon_exp", BuildingID: t.BuildingID, BuildingType: t.BuildingType, Research: t.Research, TargetID: t.TargetID, LevelUp: summon.Grade > before})
			}
			t.StartAt = now
			t.FinishAt = now + FabaoWarmCycleSec
			kept = append(kept, t)
		default:
			// 未知任务直接丢弃。
		}
	}
	st.Home.Tasks = kept
	st.checkHomeLevelUp()
	return changes
}

// HomeNeedExp 当前等级升到下一级所需经验；满级返回 0。
func (st *PlayerState) HomeNeedExp() int64 {
	rules := HomeRule()
	if rules == nil {
		return 0
	}
	if HomeGradeMax() > 0 && st.Home.Grade >= HomeGradeMax() {
		return 0
	}
	return rules.GradeExpBase * int64(st.Home.Grade)
}

func (st *PlayerState) checkHomeLevelUp() {
	rules := HomeRule()
	if rules == nil {
		return
	}
	max := HomeGradeMax()
	for {
		if max > 0 && st.Home.Grade >= max {
			st.Home.Exp = 0
			return
		}
		need := rules.GradeExpBase * int64(st.Home.Grade)
		if need <= 0 || st.Home.Exp < need {
			return
		}
		st.Home.Exp -= need
		st.Home.Grade++
	}
}

// HomeGradeExp 返回等级/当前经验/升级所需经验（供 1165 下发）。
func (st *PlayerState) HomeGradeExp() (grade int32, cur, max int64) {
	return st.Home.Grade, st.Home.Exp, st.HomeNeedExp()
}

// HomeCounts 返回妖仆统计：建造占用 / 灵物占用 / 总数 / 上限。
func (st *PlayerState) HomeCounts() (buildcnt, lingwucnt, total, uplimit int32) {
	for _, b := range st.Home.Buildings {
		if strings.HasPrefix(b.Type, "L") {
			if req, ok := HomeLingcai(b.Type); ok {
				lingwucnt += req.Yaofu
			}
			continue
		}
		if req, ok := HomeConstruct(b.Type); ok {
			buildcnt += req.Yaofu
		}
	}
	return buildcnt, lingwucnt, st.Home.Servants, st.HomeEffectiveServantCap()
}

// HomeFreeServants 当前空闲妖仆数。
func (st *PlayerState) HomeFreeServants() int32 {
	b, l, total, _ := st.HomeCounts()
	free := total - b - l
	if free < 0 {
		free = 0
	}
	return free
}

// HomeSpotOccupied 判断同一 zone 内是否已有建筑/灵材与目标像素位置重叠。
//
// 客户端家园允许在一个 zone 内自由摆放多座建筑（灵材可以种在建筑旁边），
// 因此不能按 zone 独占；只有像素位置几乎重合时才视为“该位置已有建筑”。
func (st *PlayerState) HomeSpotOccupied(zone, x, y int32, ignoreID uint32) bool {
	const minGap int32 = 32 // 像素；小于该距离视为同一位置
	for _, b := range st.Home.Buildings {
		if b.ZoneID != zone || b.ID == ignoreID {
			continue
		}
		dx, dy := b.X-x, b.Y-y
		if dx < 0 {
			dx = -dx
		}
		if dy < 0 {
			dy = -dy
		}
		if dx < minGap && dy < minGap {
			return true
		}
	}
	return false
}

// homeZoneValid 判断 zone 是否可建造：1..N 为基础地块，1001..1000+N 为
// 客户端镜像出来的另一块地（两套 zone 是不同物理位置，可各放一座建筑）。
func homeZoneValid(zone int32) bool {
	rules := HomeRule()
	if rules == nil {
		return false
	}
	n := rules.BuildableZoneCnt
	return (zone >= 1 && zone <= n) || (zone >= 1001 && zone <= 1000+n)
}

// HomePlace 放置建筑/灵材地块。返回新建筑 id、状态（0/1）与失败提示。
func (st *PlayerState) HomePlace(typeID string, zone, x, y, dir int32, now int64) (uint32, int32, string) {
	rules := HomeRule()
	if st == nil || rules == nil {
		return 0, 0, "家园系统未就绪"
	}
	if !homeZoneValid(zone) {
		return 0, 0, "该位置无法建造"
	}
	if st.HomeSpotOccupied(zone, x, y, 0) {
		return 0, 0, "该位置已有建筑，请先拆除"
	}
	var lingqiCost int64
	var yaofu int32
	var needLevel int32
	var needGrade int32
	var needResearch string
	var bticks int64
	isLingcai := strings.HasPrefix(typeID, "L")
	if isLingcai {
		req, ok := HomeLingcai(typeID)
		if !ok {
			return 0, 0, "未知的灵材类型"
		}
		lingqiCost, yaofu, needLevel, needResearch = req.Lingqi, req.Yaofu, req.Level, req.Research
	} else {
		req, ok := HomeConstruct(typeID)
		if !ok {
			return 0, 0, "未知的建筑类型"
		}
		lingqiCost, yaofu, needLevel, needGrade = req.Lingqi, req.Yaofu, req.Level, req.Grade
		needResearch, bticks = req.Research, homeScaleDuration(req.Bticks, st.HomeBuildSpeedPct())
	}
	if int32(st.Level) < needLevel {
		return 0, 0, "人物等级不足"
	}
	if needGrade > 0 && st.Home.Grade < needGrade {
		return 0, 0, "家园等级不足"
	}
	if needResearch != "" && !st.HomeLearned(needResearch) {
		return 0, 0, "尚未研究对应科技"
	}
	if yaofu > 0 && st.HomeFreeServants() < yaofu {
		return 0, 0, "妖仆数量不足"
	}
	if st.Home.Lingqi < lingqiCost {
		return 0, 0, "灵气不足"
	}

	st.Home.Lingqi -= lingqiCost
	id := st.Home.NextBuildID
	st.Home.NextBuildID++
	building := HomeBuilding{ID: id, Type: typeID, ZoneID: zone, X: x, Y: y, Dir: dir}
	state := int32(0)
	if bticks > 0 {
		building.State = 1
		building.FinishAt = now + bticks
		state = 1
	}
	st.Home.Buildings = append(st.Home.Buildings, building)

	switch {
	case bticks > 0:
		st.Home.Tasks = append(st.Home.Tasks, HomeTask{
			Kind: HomeTaskBuild, BuildingID: id, BuildingType: typeID,
			Research: typeID, StartAt: now, FinishAt: now + bticks,
		})
	case isLingcai:
		st.Home.Tasks = append(st.Home.Tasks, HomeTask{
			Kind: HomeTaskPlant, BuildingID: id, BuildingType: typeID,
			Research: typeID, StartAt: now, FinishAt: now + homeScaleDuration(rules.PlantGrowSec, st.HomePlantSpeedPct()),
		})
	default:
		if y := HomeServantYForHouse(typeID); y != "" && st.Home.Servants < st.HomeEffectiveServantCap() {
			st.Home.Tasks = append(st.Home.Tasks, HomeTask{
				Kind: HomeTaskBreed, BuildingID: id, BuildingType: typeID,
				Research: y, StartAt: now, FinishAt: now + homeScaleDuration(rules.ServantCycleSec, st.HomeBreedSpeedPct()), CycleSec: rules.ServantCycleSec,
			})
		}
	}
	return id, state, ""
}

// HomeMove 移动建筑到新坐标/zone。
func (st *PlayerState) HomeMove(id uint32, zone, x, y, dir int32) string {
	rules := HomeRule()
	if st == nil || rules == nil {
		return "家园系统未就绪"
	}
	b := st.homeBuilding(id)
	if b == nil {
		return "建筑不存在"
	}
	if !homeZoneValid(zone) {
		return "该位置无法放置"
	}
	if st.HomeSpotOccupied(zone, x, y, id) {
		return "该位置已有建筑"
	}
	b.ZoneID, b.X, b.Y, b.Dir = zone, x, y, dir
	return ""
}

// HomeDelete 拆除建筑并清理其任务。
func (st *PlayerState) HomeDelete(id uint32) string {
	if st == nil {
		return "家园系统未就绪"
	}
	idx := -1
	for i := range st.Home.Buildings {
		if st.Home.Buildings[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "建筑不存在"
	}
	st.Home.Buildings = append(st.Home.Buildings[:idx], st.Home.Buildings[idx+1:]...)
	tasks := st.Home.Tasks[:0]
	for _, t := range st.Home.Tasks {
		if t.BuildingID != id {
			tasks = append(tasks, t)
		}
	}
	st.Home.Tasks = tasks
	return ""
}

// HomeIsResearchHost 判断该建筑类型是否可作为研究载体（科技依赖建筑）。
func HomeIsResearchHost(typeID string) bool {
	for _, req := range homeResearch {
		if req.DependBuilding == typeID {
			return true
		}
	}
	return false
}

// HomeResearchOptions 返回该研究院当前可研究的科技（未学、前置已满足、等级足够）。
func (st *PlayerState) HomeResearchOptions(buildingType string) []string {
	out := []string{}
	for _, sid := range HomeAllResearchIDs() {
		req, ok := HomeResearch(sid)
		if !ok || req.DependBuilding != buildingType || st.HomeLearned(sid) {
			continue
		}
		if req.DependTech != "" && !st.HomeLearned(req.DependTech) {
			continue
		}
		if int32(st.Level) < req.DependLevel {
			continue
		}
		out = append(out, sid)
	}
	return out
}

// HomeStartResearch 开始研究科技。
func (st *PlayerState) HomeStartResearch(buildingID uint32, sid string, now int64) string {
	if st == nil {
		return "家园系统未就绪"
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return "建筑不存在"
	}
	if b.State != 0 {
		return "建筑尚未建造完成"
	}
	req, ok := HomeResearch(sid)
	if !ok {
		return "未知的科技"
	}
	if req.DependBuilding != b.Type {
		return "该建筑无法研究此科技"
	}
	if st.HomeLearned(sid) {
		return "该科技已研究"
	}
	if req.DependTech != "" && !st.HomeLearned(req.DependTech) {
		return "前置科技未研究"
	}
	if int32(st.Level) < req.DependLevel {
		return "人物等级不足"
	}
	if st.homeTask(buildingID, HomeTaskResearch) != nil {
		return "该建筑正在研究中"
	}
	if st.Home.Lingqi < req.Lqcnt {
		return "灵气不足"
	}
	st.Home.Lingqi -= req.Lqcnt
	st.Home.Tasks = append(st.Home.Tasks, HomeTask{
		Kind: HomeTaskResearch, BuildingID: buildingID, BuildingType: b.Type,
		Research: sid, StartAt: now, FinishAt: now + req.Bticks,
	})
	return ""
}

// HomeRipeBuildings 返回所有已成熟、可采集的灵材地块 id。
func (st *PlayerState) HomeRipeBuildings(now int64) []uint32 {
	var out []uint32
	for _, t := range st.Home.Tasks {
		if t.Kind != HomeTaskPlant {
			continue
		}
		if t.Ripe || now >= t.FinishAt {
			out = append(out, t.BuildingID)
		}
	}
	return out
}

// HomeBuildingRows 组装 1154 建筑列表（handler 与登录共用）。
func (st *PlayerState) HomeBuildingRows() []interface{} {
	rows := make([]interface{}, 0, len(st.Home.Buildings))
	for _, b := range st.Home.Buildings {
		rows = append(rows, map[string]interface{}{
			"buildingid": int32(b.ID),
			"type":       b.Type,
		})
	}
	return rows
}

// HomeResearchRows 组装 1176：进行中的任务按起止时间下发；无任务建筑补一条
// pass=finish=now 的占位行，客户端据此才能点开建造/拆除面板。
func (st *PlayerState) HomeResearchRows(now int64) []interface{} {
	tick := int32(1)
	if r := HomeRule(); r != nil {
		tick = int32(r.ClientTickPerSec)
	}
	rows := make([]interface{}, 0, len(st.Home.Tasks)+len(st.Home.Buildings))
	hasTask := map[uint32]bool{}
	for _, t := range st.Home.Tasks {
		hasTask[t.BuildingID] = true
		// tick 域必须是「相对任务起点」而非 unix 绝对秒，理由三处：
		//  1. 进度条 pgr_exp:set_range(finish_tick)+pos_to(pass_tick)（construct_create.lua.dec:94-95）
		//     把两值当 max/current；用 unix 秒时进度恒为 99.9999%。
		//  2. 倒计时 (finish-pass)/tick_per_sec 用差值，相对值同样得剩余秒。
		//  3. 字段是 int32，unix 秒 2038 溢出（实测 start=2^31 时下发为负数）。
		// pass=已过秒、finish=总秒；StartAt 缺失时退化为 0，保证 finish>=pass。
		start := t.StartAt
		if start <= 0 || start > now {
			start = now
		}
		passed := now - start
		if passed < 0 {
			passed = 0
		}
		total := t.FinishAt - start
		if total < passed {
			total = passed
		}
		rows = append(rows, map[string]interface{}{
			"buildingid":   int32(t.BuildingID),
			"research":     t.Research,
			"pass_tick":    int32(passed),
			"finish_tick":  int32(total),
			"tick_per_sec": tick,
		})
	}
	for _, b := range st.Home.Buildings {
		if hasTask[b.ID] {
			continue
		}
		rows = append(rows, map[string]interface{}{
			"buildingid":   int32(b.ID),
			"research":     b.Type,
			"pass_tick":    int32(0),
			"finish_tick":  int32(0),
			"tick_per_sec": tick,
		})
	}
	return rows
}

// HomeScienceValues 组装 1177 已学科技列表。
func (st *PlayerState) HomeScienceValues() []interface{} {
	out := make([]interface{}, 0, len(st.Home.Learned))
	for _, s := range st.Home.Learned {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// HomeGatherPreview 校验某块灵材可否采集，返回收获物品 cType 与数量。
// 只读，不修改状态；真正发放在 handler 完成物品发放后调用 HomeGatherCommit。
func (st *PlayerState) HomeGatherPreview(buildingID uint32, now int64) (string, int32, string) {
	if st == nil {
		return "", 0, "家园系统未就绪"
	}
	b := st.homeBuilding(buildingID)
	if b == nil || !strings.HasPrefix(b.Type, "L") {
		return "", 0, "该地块不存在"
	}
	t := st.homeTask(buildingID, HomeTaskPlant)
	if t == nil {
		return "", 0, "该地块没有种植"
	}
	if !t.Ripe && now < t.FinishAt {
		return "", 0, "灵材尚未成熟"
	}
	req, ok := HomeLingcai(b.Type)
	if !ok {
		return "", 0, "灵材配置缺失"
	}
	item, count, ok := HomeHarvestItem(b.Type)
	if !ok || item == "" || count <= 0 {
		return "", 0, "灵材收获产物缺失"
	}
	if st.Home.Lingqi < req.Lingqi {
		return "", 0, "灵气不足，无法继续种植"
	}
	return item, count, ""
}

// HomeGatherCommit 收获后扣灵气/加经验/重置为下一轮生长。
func (st *PlayerState) HomeGatherCommit(buildingID uint32, now int64) {
	if st == nil {
		return
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return
	}
	req, ok := HomeLingcai(b.Type)
	if !ok {
		return
	}
	t := st.homeTask(buildingID, HomeTaskPlant)
	if t == nil {
		return
	}
	st.Home.Lingqi -= req.Lingqi
	if st.Home.Lingqi < 0 {
		st.Home.Lingqi = 0
	}
	st.Home.Exp += HomeRule().GatherExp
	st.Home.TodayGather++
	t.Ripe = false
	t.StartAt = now
	t.FinishAt = now + homeScaleDuration(HomeRule().PlantGrowSec, st.HomePlantSpeedPct())
	st.checkHomeLevelUp()
}
