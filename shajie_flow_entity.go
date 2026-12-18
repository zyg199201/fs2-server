package fs2server

// shajie_flow_entity.go —— 流程实体与单位查询（由 shajie_flow_data.go 拆分，仅文件组织调整，语义不变）。

// EntityByKey 按 key 取节点内实体与下标。
func (n ShajieFlowNode) EntityByKey(key string) (ShajieFlowEntity, int, bool) {
	for i, e := range n.Entities {
		if e.Key == key {
			return e, i, true
		}
	}
	return ShajieFlowEntity{}, -1, false
}

// PatrolByKey 按 key 取节点内巡逻实体与下标。
func (n ShajieFlowNode) PatrolByKey(key string) (ShajieFlowPatrol, int, bool) {
	for i, p := range n.Patrols {
		if p.Key == key {
			return p, i, true
		}
	}
	return ShajieFlowPatrol{}, -1, false
}

// Fight 按副本名 + 任务 id 取战斗编成；无配置返回 ok=false（调用方回退通用模板，
// 不臆造编成）。
func (d *ShajieFlowDataFile) Fight(name, questID string) (ShajieFlowFight, bool) {
	c := d.Copy(name)
	if c == nil || questID == "" {
		return ShajieFlowFight{}, false
	}
	for _, f := range c.Fights {
		if f.Quest == questID {
			return f, true
		}
	}
	return ShajieFlowFight{}, false
}

// UnitHP 解析某单位在指定难度下的 HP；口径见 ShajieFlowUnit。
// 难度缺配置或比例基准缺失时返回 ok=false，调用方不得用猜测值兜底。
func (f ShajieFlowFight) UnitHP(u ShajieFlowUnit, difficulty string) (int32, bool) {
	if len(u.HPByDifficulty) > 0 {
		hp, ok := u.HPByDifficulty[difficulty]
		if !ok || hp <= 0 {
			return 0, false
		}
		return hp, true
	}
	if u.HPRatioOfBoss > 0 {
		for _, b := range f.Units {
			if !b.Boss {
				continue
			}
			base, ok := f.UnitHP(b, difficulty)
			if !ok {
				return 0, false
			}
			hp := int32(float64(base) * u.HPRatioOfBoss)
			if hp < 1 {
				hp = 1
			}
			return hp, true
		}
		return 0, false
	}
	if u.HP > 0 {
		return u.HP, true
	}
	return 0, false
}
