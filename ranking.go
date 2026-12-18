package fs2server

// ranking.go —— 排行榜服务：存档扫描缓存、排序分页、个人名次、每日名次快照。
//
// 设计：docs/superpowers/specs/2026-12-08-排行榜修复-design.md
//
// 数据源：ScanPlayers(cfg.PlayersDir) 扫到的全部存档（含离线玩家），
// 请求者本人的实时 State 只覆盖「本次工作副本」，不写回缓存，避免跨 actor
// 读活对象造成数据竞争。

import (
	"fmt"
	fabaocfg "fs2server/internal/fabao"
	questcfg "fs2server/internal/quest"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

const (
	rankingPageSize = 10
	rankingCacheTTL = 30 * time.Second
)

// 北京时间；快照按北京时间的自然日切换。
var cstZone = time.FixedZone("CST", 8*3600)

// rankSnapshot 是每日名次快照。ranks 的 key 为榜类型（含过滤参数），
// value 为「实体键 → 名次」。
type rankSnapshot struct {
	Date  string                      `msgpack:"date"`
	Ranks map[string]map[string]int32 `msgpack:"ranks"`
}

// RankingService 是排行榜的运行时服务。
type RankingService struct {
	playersDir string
	snapPath   string

	mu      sync.Mutex
	cache   map[uint32]*PlayerState
	cacheAt time.Time
	snap    rankSnapshot

	online func(uint32) bool
	now    func() time.Time
}

// NewRankingService 创建服务并尝试载入已有快照。
func NewRankingService(playersDir string) *RankingService {
	s := &RankingService{
		playersDir: playersDir,
		// 放在 players 的同级，避免被 ScanPlayers 当成存档反复告警。
		snapPath: filepath.Join(filepath.Dir(playersDir), "rank_snapshot.msgpack"),
		now:      time.Now,
	}
	s.loadSnapshot()
	return s
}

// SetOnline 注入在线判断（法宝榜的 online 列）。
func (s *RankingService) SetOnline(fn func(uint32) bool) {
	if s == nil {
		return
	}
	s.online = fn
}

func (s *RankingService) loadSnapshot() {
	b, err := os.ReadFile(s.snapPath)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("rank: 读快照失败 %s: %v", s.snapPath, err)
		}
		return
	}
	var snap rankSnapshot
	if err := msgpack.Unmarshal(b, &snap); err != nil {
		log.Printf("rank: 解析快照失败 %s: %v", s.snapPath, err)
		return
	}
	if snap.Ranks == nil {
		snap.Ranks = map[string]map[string]int32{}
	}
	s.snap = snap
}

// currentStates 返回扫描缓存（30 秒 TTL），并把请求者本人的实时状态覆盖进去。
// 覆盖只发生在工作副本上，缓存本身保持磁盘快照。
func (s *RankingService) currentStates(self *PlayerState) map[uint32]*PlayerState {
	s.mu.Lock()
	now := s.now()
	if s.cache == nil || now.Sub(s.cacheAt) > rankingCacheTTL {
		m, err := ScanPlayers(s.playersDir)
		if err != nil {
			log.Printf("rank: 扫描存档失败 %s: %v", s.playersDir, err)
			if s.cache == nil {
				s.cache = map[uint32]*PlayerState{}
			}
		} else {
			s.cache = m
			s.cacheAt = now
		}
	}
	base := s.cache
	s.mu.Unlock()

	if self == nil || self.UID == 0 {
		return base
	}
	out := make(map[uint32]*PlayerState, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	out[self.UID] = self
	return out
}

// ---- 榜单构建 ----

var (
	achievePointOnce sync.Once
	achievePointByID map[int32]int32
)

func achievePointOf(id int32) int32 {
	achievePointOnce.Do(func() {
		achievePointByID = map[int32]int32{}
		for _, c := range questcfg.AchievementConfigs() {
			achievePointByID[c.ID] = c.Point
		}
	})
	return achievePointByID[id]
}

func rankHeroAbility(st *PlayerState) int32 {
	return HeroAbility(LoadAbilityConfig(), CharAttributes(st))
}

func newPlayerRow(st *PlayerState, score int64) RankRow {
	return RankRow{
		UID:    st.UID,
		Name:   st.Name,
		School: st.School,
		Score:  score,
		key:    fmt.Sprintf("%d", st.UID),
	}
}

func gradeRows(states map[uint32]*PlayerState, school int32) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		if school > 0 && st.School != school {
			continue
		}
		r := newPlayerRow(st, int64(st.Level))
		r.tiebreak = int64(st.Exp)
		rows = append(rows, r)
	}
	return rows
}

func achieveRows(states map[uint32]*PlayerState) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		var point int32
		for id := range st.AchieveDone {
			point += achievePointOf(id)
		}
		rows = append(rows, newPlayerRow(st, int64(point)))
	}
	return rows
}

func abilityRows(states map[uint32]*PlayerState, school int32, jingjie int32) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		if school > 0 && st.School != school {
			continue
		}
		if jingjie > 0 && int32(st.JIngjie) != jingjie {
			continue
		}
		rows = append(rows, newPlayerRow(st, int64(rankHeroAbility(st))))
	}
	return rows
}

func cashRows(states map[uint32]*PlayerState) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		rows = append(rows, newPlayerRow(st, int64(st.Cash)))
	}
	return rows
}

func xuanGuanRows(states map[uint32]*PlayerState, jingjie int32) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		if jingjie > 0 && int32(st.JIngjie) != jingjie {
			continue
		}
		if st.XuanGuanBestLevel <= 0 {
			continue
		}
		rows = append(rows, newPlayerRow(st, int64(st.XuanGuanBestLevel)))
	}
	return rows
}

func kindRows(states map[uint32]*PlayerState, kind int32) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		if locationKindOf(st) != kind {
			continue
		}
		r := newPlayerRow(st, int64(rankHeroAbility(st)))
		r.SchoolDepartment = departmentNameOf(st)
		rows = append(rows, r)
	}
	return rows
}

func summonSingleRows(states map[uint32]*PlayerState) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		for i := range st.Summons {
			s := &st.Summons[i]
			if s.SummonID == 0 || s.TypeID == 0 {
				continue
			}
			rows = append(rows, RankRow{
				UID:      st.UID,
				Name:     st.Name,
				School:   st.School,
				Score:    int64(summonFightPoint(s, SummonPanelAttrs(s))),
				Type:     int32(s.TypeID),
				SummonID: s.SummonID,
				Grow:     int32(s.Grow),
				tiebreak: int64(s.Grade),
				key:      fmt.Sprintf("%d:%d", st.UID, s.SummonID),
			})
		}
	}
	return rows
}

func summonAllRows(states map[uint32]*PlayerState) []RankRow {
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		if len(st.Summons) == 0 {
			continue
		}
		var total int64
		var best int32
		var strongest int32 = -1
		valid := 0
		for i := range st.Summons {
			s := &st.Summons[i]
			if s.SummonID == 0 || s.TypeID == 0 {
				continue
			}
			valid++
			fp := int32(summonFightPoint(s, SummonPanelAttrs(s)))
			total += int64(fp)
			if fp > strongest {
				strongest = fp
				best = int32(s.TypeID)
			}
		}
		if valid == 0 {
			continue
		}
		r := newPlayerRow(st, total)
		r.Type = best
		rows = append(rows, r)
	}
	return rows
}

func fabaoRows(states map[uint32]*PlayerState, assist bool, onlineFn func(uint32) bool) []RankRow {
	cfg := LoadAbilityConfig()
	rows := make([]RankRow, 0, len(states))
	for _, st := range states {
		for i := range st.FabaoList {
			f := &st.FabaoList[i]
			fc, ok := fabaocfg.FabaoConfigByTypeID(f.TypeID)
			if !ok || fc == nil {
				continue
			}
			// 攻击榜收「攻击」；辅助榜收「辅助」+「防御」，避免防御法宝无榜可上。
			if assist {
				if fc.Type != "辅助" && fc.Type != "防御" {
					continue
				}
			} else if fc.Type != "攻击" {
				continue
			}
			online := int32(0)
			if onlineFn != nil && onlineFn(st.UID) {
				online = 1
			}
			rows = append(rows, RankRow{
				UID:    st.UID,
				Name:   st.Name,
				School: st.School,
				Score:  int64(FabaoAbility(cfg, f.Props, f.Jingjie)),
				Type:   int32(f.TypeID),
				Online: online,
				key:    fmt.Sprintf("%d:%d", st.UID, f.FabaoID),
			})
		}
	}
	return rows
}

// buildRowsFrom 用给定的存档集合构建未排名行。states 由调用方决定是否覆盖本人。
func (s *RankingService) buildRowsFrom(states map[uint32]*PlayerState, typ, filter int32) []RankRow {
	switch typ {
	case RankTypeGradeAll:
		return gradeRows(states, 0)
	case RankTypeGradeSchool:
		return gradeRows(states, filter)
	case RankTypeAchieve:
		return achieveRows(states)
	case RankTypeAbilityAll:
		return abilityRows(states, 0, 0)
	case RankTypeAbilitySchool:
		return abilityRows(states, filter, 0)
	case RankTypeJingjieAbility:
		return abilityRows(states, 0, filter)
	case RankTypeCash:
		return cashRows(states)
	case RankTypeXuanGuan:
		return xuanGuanRows(states, filter)
	case RankTypeStrengthKindOut, RankTypeStrengthKindHeal,
		RankTypeStrengthKindCtrl, RankTypeStrengthKindDef:
		return kindRows(states, typ)
	case RankTypeSummonSingle:
		return summonSingleRows(states)
	case RankTypeSummonAll:
		return summonAllRows(states)
	case RankTypeFabaoAttack:
		return fabaoRows(states, false, s.online)
	case RankTypeFabaoAssist:
		return fabaoRows(states, true, s.online)
	}
	return nil
}

func sortRankRows(rows []RankRow) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.tiebreak != b.tiebreak {
			return a.tiebreak > b.tiebreak
		}
		if a.UID != b.UID {
			return a.UID < b.UID
		}
		return a.key < b.key
	})
}

// snapshotKey 生成快照的榜单 key：带过滤的榜追加过滤参数。
func snapshotKey(typ, filter int32) string {
	switch typ {
	case RankTypeGradeSchool, RankTypeAbilitySchool,
		RankTypeJingjieAbility, RankTypeXuanGuan:
		return fmt.Sprintf("%d:%d", typ, filter)
	}
	return fmt.Sprintf("%d", typ)
}

// snapshotRanks 返回指定榜单的「实体键 → 名次」副本；无基线返回 nil。
func (s *RankingService) snapshotRanks(key string) map[string]int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.snap.Ranks[key]
	if m == nil {
		return nil
	}
	out := make(map[string]int32, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Page 返回指定榜的分页数据。page 从 1 起，越界钳制；空榜 total_page=1。
func (s *RankingService) Page(typ, filter, page int32, self *PlayerState) (int32, []RankRow) {
	if !rankHasData(typ) {
		return 1, nil
	}
	rows := s.buildRowsFrom(s.currentStates(self), typ, filter)
	sortRankRows(rows)

	snap := s.snapshotRanks(snapshotKey(typ, filter))
	for i := range rows {
		rows[i].Rank = int32(i + 1)
		rows[i].ModRank = rows[i].Rank - snap[rows[i].key]
	}

	total := int32((len(rows) + rankingPageSize - 1) / rankingPageSize)
	if total < 1 {
		total = 1
	}
	if page < 1 {
		page = 1
	}
	if page > total {
		page = total
	}
	start := int((page - 1) * rankingPageSize)
	end := start + rankingPageSize
	if start > len(rows) {
		start = len(rows)
	}
	if end > len(rows) {
		end = len(rows)
	}
	out := make([]RankRow, end-start)
	copy(out, rows[start:end])
	return total, out
}

// Personal 返回玩家在指定榜的名次与升降。无数据/未上榜返回 0,0。
func (s *RankingService) Personal(typ int32, self *PlayerState) (int32, int32) {
	if self == nil || !rankHasData(typ) {
		return 0, 0
	}
	filter := int32(0)
	switch typ {
	case RankTypeGradeSchool, RankTypeAbilitySchool:
		// 门派未知时不参与门派榜，避免 filter=0 退化成总榜。
		if self.School <= 0 {
			return 0, 0
		}
		filter = self.School
	case RankTypeJingjieAbility, RankTypeXuanGuan:
		if self.JIngjie <= 0 {
			return 0, 0
		}
		filter = int32(self.JIngjie)
	case RankTypeStrengthKindOut, RankTypeStrengthKindHeal,
		RankTypeStrengthKindCtrl, RankTypeStrengthKindDef:
		// 分系榜：定位不匹配回 0。
		if locationKindOf(self) != typ {
			return 0, 0
		}
	}
	if typ == RankTypeXuanGuan && self.XuanGuanBestLevel <= 0 {
		return 0, 0
	}

	rows := s.buildRowsFrom(s.currentStates(self), typ, filter)
	sortRankRows(rows)

	// 单灵兽榜/法宝榜按条目排名：取本人第一条（已排序的最强条目）。
	itemRank := typ == RankTypeSummonSingle ||
		typ == RankTypeFabaoAttack || typ == RankTypeFabaoAssist
	prefix := fmt.Sprintf("%d:", self.UID)

	snap := s.snapshotRanks(snapshotKey(typ, filter))
	for i := range rows {
		match := rows[i].key == fmt.Sprintf("%d", self.UID)
		if itemRank {
			match = strings.HasPrefix(rows[i].key, prefix)
		}
		if !match {
			continue
		}
		rank := int32(i + 1)
		return rank, rank - snap[rows[i].key]
	}
	return 0, 0
}

// EnsureDailySnapshot 在跨天后的第一次调用生成全部榜单快照。
func (s *RankingService) EnsureDailySnapshot() {
	today := s.now().In(cstZone).Format("2006-01-02")

	s.mu.Lock()
	upToDate := s.snap.Date == today && s.snap.Ranks != nil
	s.mu.Unlock()
	if upToDate {
		return
	}

	states := s.currentStates(nil)
	ranks := map[string]map[string]int32{}
	add := func(typ, filter int32) {
		rows := s.buildRowsFrom(states, typ, filter)
		if len(rows) == 0 {
			return
		}
		sortRankRows(rows)
		m := make(map[string]int32, len(rows))
		for i := range rows {
			m[rows[i].key] = int32(i + 1)
		}
		ranks[snapshotKey(typ, filter)] = m
	}

	add(RankTypeGradeAll, 0)
	add(RankTypeAchieve, 0)
	add(RankTypeAbilityAll, 0)
	add(RankTypeCash, 0)
	add(RankTypeSummonAll, 0)
	for school := int32(1); school <= 6; school++ {
		add(RankTypeGradeSchool, school)
		add(RankTypeAbilitySchool, school)
	}
	maxJJ := int32(0)
	for _, st := range states {
		if int32(st.JIngjie) > maxJJ {
			maxJJ = int32(st.JIngjie)
		}
	}
	if maxJJ > 1000 {
		maxJJ = 1000
	}
	for jj := int32(1); jj <= maxJJ; jj++ {
		add(RankTypeJingjieAbility, jj)
		add(RankTypeXuanGuan, jj)
	}
	for kind := RankTypeStrengthKindOut; kind <= RankTypeStrengthKindDef; kind++ {
		add(kind, 0)
	}
	add(RankTypeSummonSingle, 0)
	add(RankTypeFabaoAttack, 0)
	add(RankTypeFabaoAssist, 0)

	snap := rankSnapshot{Date: today, Ranks: ranks}
	b, err := msgpack.Marshal(snap)
	if err != nil {
		log.Printf("rank: 快照序列化失败: %v", err)
		return
	}
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()
	if err := writeFileAtomic(s.snapPath, b); err != nil {
		log.Printf("rank: 写快照失败 %s: %v", s.snapPath, err)
		return
	}
	log.Printf("rank: 每日快照已生成 %s（%d 个榜单）", today, len(ranks))
}
