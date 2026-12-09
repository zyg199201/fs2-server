package fs2server

// fabao_props.go —— 法宝 S2C 值构造函数（1098/1099/1096/1097）。
//
// 登录推送与 handlers 共用同一份 builder，避免两套口径漂移。
// 属性 key 一律经 FabaoPropNameToID 反查 fabao_prop_rule（1-based），
// 不写死下标：实测 iJingjie=42、iFightPoint=45、cFazhou=46、iPos=47。
//
// wire 口径：rpc.cfg 的 ArgList[0] 是 ctx 占位，服务端 values 不含它。

import "sort"

// BuildFabaoInfoValues 1098 rpc_client_fabao_info：[fabao_id]。
func BuildFabaoInfoValues(id uint32) []interface{} {
	return []interface{}{int32(id)}
}

// BuildFabaoIPropValues 1099 rpc_client_fabao_iprop：[fabao_id, i_key_value_pair_t[]]。
//
// 必含：实例 Props、iPos（位号，列表 insert_item(pos-1) 依赖）、
// iJingjie（境界）、iFightPoint（实力）。
func BuildFabaoIPropValues(f *FabaoInstance) []interface{} {
	id := uint32(0)
	pairs := map[int32]int32{}
	if f != nil {
		id = f.FabaoID
		for k, v := range f.Props {
			pairs[k] = v
		}
		pos := f.Pos
		if pos <= 0 {
			pos = 1
		}
		if key := FabaoPropNameToID("iPos"); key > 0 {
			pairs[key] = pos
		}
		if key := FabaoPropNameToID("iJingjie"); key > 0 {
			pairs[key] = int32(f.Jingjie)
		}
		if key := FabaoPropNameToID("iFightPoint"); key > 0 {
			if ability := FabaoAbility(LoadAbilityConfig(), f.Props, f.Jingjie); ability > 0 {
				pairs[key] = ability
			}
		}
		// 法宝等级/经验：温养面板与属性面板都读这些字段。
		grade := f.Grade
		if grade == 0 {
			grade = 1
		}
		if key := FabaoPropNameToID("iGrade"); key > 0 {
			pairs[key] = int32(grade)
		}
		if key := FabaoPropNameToID("iExp"); key > 0 {
			pairs[key] = int32(f.Exp)
		}
		if key := FabaoPropNameToID("iExpNext"); key > 0 {
			pairs[key] = int32(FabaoNeedExp(grade))
		}
	}
	return []interface{}{int32(id), SortedIPropPairs(pairs)}
}

// BuildFabaoCPropValues 1096 rpc_client_fabao_cprop：[fabao_id, c_key_value_pair_t[]]。
func BuildFabaoCPropValues(id uint32, key int32, value string) []interface{} {
	return []interface{}{
		int32(id),
		[]interface{}{map[string]interface{}{"iKey": key, "cValue": value}},
	}
}

// BuildFabaoFazhenValues 1097 rpc_client_fabao_fazhen_info：[fabao_id, fazhen_info_t]。
func BuildFabaoFazhenValues(id uint32, slot *FazhenSlot) []interface{} {
	info := map[string]interface{}{"iFazhen": int32(0)}
	var props map[int32]int32
	if slot != nil {
		info["iFazhen"] = slot.Index
		props = slot.Props
	}
	info["KeyValuePair"] = SortedIPropPairs(props)
	return []interface{}{int32(id), info}
}

// SortedIPropPairs 把属性表转成 i_key_value_pair_t 数组，按 iKey 升序。
// packStruct 的 toSlice 只认 []interface{}，所以数组元素装进 []interface{}。
func SortedIPropPairs(props map[int32]int32) []interface{} {
	pairs := make([]interface{}, 0, len(props))
	for k, v := range props {
		pairs = append(pairs, map[string]interface{}{"iKey": k, "iValue": v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		ki := pairs[i].(map[string]interface{})["iKey"].(int32)
		kj := pairs[j].(map[string]interface{})["iKey"].(int32)
		return ki < kj
	})
	return pairs
}
