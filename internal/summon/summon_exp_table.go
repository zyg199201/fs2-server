package summon

// summon_exp_table.go —— 灵兽升级经验表（embed/data/summon_next_exp.json）。
//
// 权威来源：客户端 data/summon_next_exp.lua.dec 的 summon_exp_next[grade]。
// 客户端 iExpNext 直接按 iGrade 查同一张表，服务端升级门槛必须逐项一致，
// 否则经验条与实际升级点错位。启动强校验：恰好 120 项、全为正、严格递增，
// 非法直接退出，避免带病上线。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"sync"
)

// SummonGradeMax 灵兽等级上限（= 经验表项数 120）。
const SummonGradeMax uint32 = 120

type summonExpFile struct {
	Version int      `json:"version"`
	Values  []uint32 `json:"values"`
}

var (
	summonExpOnce sync.Once
	summonExpTbl  []uint32 // index=grade；index 0 恒 0
	summonExpErr  error
)

// LoadSummonExpTable 加载并校验经验表（单例）。返回的切片 index 即等级。
func LoadSummonExpTable() ([]uint32, error) {
	summonExpOnce.Do(func() {
		summonExpTbl, summonExpErr = LoadSummonExpFromFS(assets.EmbedAll)
	})
	return summonExpTbl, summonExpErr
}

// MustLoadSummonExpTable 启动强校验：配置缺失/非法直接退出。
func MustLoadSummonExpTable() {
	if _, err := LoadSummonExpTable(); err != nil {
		log.Fatalf("summon_exp_table: 配置加载失败: %v", err)
	}
}

// SummonNextExp 返回 grade 升到 grade+1 所需经验；越界返回 0。
func SummonNextExp(grade uint32) uint32 {
	if grade < 1 || grade > SummonGradeMax {
		return 0
	}
	tbl, err := LoadSummonExpTable()
	if err != nil || int(grade) >= len(tbl) {
		return 0
	}
	return tbl[grade]
}

func LoadSummonExpFromFS(fsys fs.FS) ([]uint32, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/summon_next_exp.json")
	if err != nil {
		return nil, fmt.Errorf("读 summon_next_exp.json: %w", err)
	}
	var f summonExpFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析 summon_next_exp.json: %w", err)
	}
	if len(f.Values) != int(SummonGradeMax) {
		return nil, fmt.Errorf("values 必须 %d 项，实得 %d", SummonGradeMax, len(f.Values))
	}
	tbl := make([]uint32, len(f.Values)+1)
	for i, v := range f.Values {
		grade := i + 1
		if v == 0 {
			return nil, fmt.Errorf("grade=%d 门槛为 0", grade)
		}
		if grade > 1 && v <= f.Values[i-1] {
			return nil, fmt.Errorf("grade=%d 门槛 %d 未大于上一级 %d", grade, v, f.Values[i-1])
		}
		tbl[grade] = v
	}
	return tbl, nil
}
