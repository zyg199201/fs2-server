package handlers

// handlers/unpack.go —— handler 层统一的参数解包/校验模块。
//
// 规范：除本文件与 equip_guard.go（统一 guard/reject 辅助）外，handler 生产代码
// 不得直接出现 args[i] / len(args)；需要访问原始参数时统一调用这里的函数。
// 所有函数只做读取与校验，不修改任何玩家状态。

import (
	"strconv"

	"fs2server"
	"fs2server/internal/validate"
)

func argLen(args []interface{}) int { return len(args) }

func argValue(args []interface{}, i int) (interface{}, bool) {
	if i < 0 || i >= len(args) {
		return nil, false
	}
	return args[i], true
}

func argMap(args []interface{}, i int) (map[string]interface{}, bool) {
	v, ok := argValue(args, i)
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]interface{})
	return m, ok
}

// argInt32 取 args 里第 i 个 int32 参数，缺失或类型不符时返回零值与 false。
// 统一委托 internal/validate 做严格类型校验，禁止静默接受其它类型。
func argInt32(args []interface{}, i int) (int32, bool) {
	v, err := validate.Int32(args, i, validate.MinInt32, validate.MaxInt32)
	return v, err == nil
}

// argString 取 args 里第 i 个 string 参数，委托 internal/validate 校验类型与长度上限。
func argString(args []interface{}, i int) (string, bool) {
	s, err := validate.String(args, i, 4096)
	return s, err == nil
}

func equip2ArgInt32(args []interface{}, i int) (int32, bool) {
	return argInt32(args, i)
}

func equip2ArgString(args []interface{}, i int) (string, bool) {
	if i < 0 || i >= len(args) {
		return "", false
	}
	s, ok := args[i].(string)
	return s, ok
}

// equip2ArgIDs 解析 array<int32> 参数（UnpackCall 产出 []interface{}）。
func equip2ArgIDs(args []interface{}, i int) []int32 {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []int32:
		return v
	case []interface{}:
		out := make([]int32, 0, len(v))
		for _, item := range v {
			if n, ok := item.(int32); ok {
				out = append(out, n)
			}
		}
		return out
	}
	return nil
}

func fabaoArgID(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

func fabaoArgString(args []interface{}, i int) (string, bool) {
	if i < 0 || i >= len(args) {
		return "", false
	}
	s, ok := args[i].(string)
	return s, ok
}

// fabaoLockSet 把 lock_list（array:-1 → []interface{} 或 []int32）转成集合。
func fabaoLockSet(args []interface{}, i int) map[int32]bool {
	out := map[int32]bool{}
	if i < 0 || i >= len(args) {
		return out
	}
	switch v := args[i].(type) {
	case []int32:
		for _, k := range v {
			out[k] = true
		}
	case []interface{}:
		for _, item := range v {
			if k, ok := fabaoAsInt32(item); ok {
				out[k] = true
			}
		}
	}
	return out
}

func summonArgID(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

func summonArgString(args []interface{}, i int) (string, bool) {
	if i < 0 || i >= len(args) {
		return "", false
	}
	s, ok := args[i].(string)
	return s, ok
}

// summonStrictInt32List 严格校验 int32 数组参数（供 parse 阶段在入队前返回 false）。
func summonStrictInt32List(args []interface{}, i int, allowEmpty bool, maxItems int) ([]int32, bool) {
	if i < 0 || i >= len(args) {
		return nil, false
	}
	var out []int32
	switch v := args[i].(type) {
	case []int32:
		out = v
	case []interface{}:
		out = make([]int32, 0, len(v))
		for _, item := range v {
			n, ok := item.(int32)
			if !ok {
				return nil, false
			}
			out = append(out, n)
		}
	default:
		return nil, false
	}
	if (!allowEmpty && len(out) == 0) || (maxItems > 0 && len(out) > maxItems) {
		return nil, false
	}
	return out, true
}

// summonStrictStringList 严格校验字符串数组参数及单条长度。
func summonStrictStringList(args []interface{}, i int, allowEmpty bool, maxItems, maxElem int) ([]string, bool) {
	if i < 0 || i >= len(args) {
		return nil, false
	}
	var out []string
	switch v := args[i].(type) {
	case []string:
		out = v
	case []interface{}:
		out = make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
	default:
		return nil, false
	}
	if (!allowEmpty && len(out) == 0) || (maxItems > 0 && len(out) > maxItems) {
		return nil, false
	}
	for _, s := range out {
		if maxElem > 0 && len(s) > maxElem {
			return nil, false
		}
	}
	return out, true
}

// summonArgStrings 解 array:-1 的 string 数组；UnpackCall 产出 []interface{}。
func summonArgStrings(args []interface{}, i int) []string {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	}
	return nil
}

func equipLegacyArgStringSlice(args []interface{}, i int) []string {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return []string{v}
	}
	return nil
}

// parseUIDArg 从 dispatch 解出的实参里取 uid：支持 int32 与十进制字符串
// （565 客户端送 string，352/353 一类送 int32）。
func parseUIDArg(args []interface{}, i int) (uint32, bool) {
	if i >= len(args) {
		return 0, false
	}
	if s, ok := args[i].(string); ok {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			return 0, false
		}
		return uint32(n), true
	}
	n, ok := argInt32(args, i)
	if !ok || n <= 0 {
		return 0, false
	}
	return uint32(n), true
}

// ---- 域内复杂解包（兼容历史形状，但所有字段都做严格校验） ----

// parseBagMoveArgs 解 379 整理/移动参数：1 参为 map，兼容历史 2 参 (instID, map)。
func parseBagMoveArgs(args []interface{}) (map[string]interface{}, int32, error) {
	if err := validate.ArgCount(args, 1, 2); err != nil {
		return nil, 0, err
	}
	if len(args) == 2 {
		instID, err := validate.Int32(args, 0, 1, validate.MaxInt32)
		if err != nil {
			return nil, 0, err
		}
		move, err := validate.Map(args, 1)
		if err != nil {
			return nil, 0, err
		}
		return move, instID, nil
	}
	move, err := validate.Map(args, 0)
	if err != nil {
		return nil, 0, err
	}
	return move, 0, nil
}

// parseShajieStepReqArgs 严格解 661 的副本选择参数（map 或三元素 slice）。
func parseShajieStepReqArgs(a *fs2server.PlayerActor, op string, args []interface{}) (string, string, int32, bool) {
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, op, err)
		return "", "", 0, false
	}
	v, _ := argValue(args, 0)
	var (
		name string
		diff string
		step int32
		ok   bool
	)
	switch x := v.(type) {
	case map[string]interface{}:
		vals := []interface{}{x["shajie_name"], x["diffcult"], x["step"]}
		if name, ok = guardString(a, op, vals, 0, 128, false); !ok {
			return "", "", 0, false
		}
		if diff, ok = guardString(a, op, vals, 1, 64, false); !ok {
			return "", "", 0, false
		}
		if step, ok = guardInt32(a, op, vals, 2, 1, 2147483647); !ok {
			return "", "", 0, false
		}
	case []interface{}:
		if len(x) != 3 {
			reject(a, op, "invalid struct field count")
			return "", "", 0, false
		}
		if name, ok = guardString(a, op, x, 0, 128, false); !ok {
			return "", "", 0, false
		}
		if diff, ok = guardString(a, op, x, 1, 64, false); !ok {
			return "", "", 0, false
		}
		if step, ok = guardInt32(a, op, x, 2, 1, 2147483647); !ok {
			return "", "", 0, false
		}
	default:
		reject(a, op, "invalid argument type")
		return "", "", 0, false
	}
	return name, diff, step, true
}

// parseShajieLeaderSettingArgs 严格解 999 起票设置：1~2 个值，支持 map/slice/int32 兼容形状。
func parseShajieLeaderSettingArgs(a *fs2server.PlayerActor, op string, args []interface{}) (string, string, int32, bool) {
	if err := validate.ArgCount(args, 1, 2); err != nil {
		rejectErr(a, op, err)
		return "", "", 0, false
	}
	v0, _ := argValue(args, 0)
	if !validVoteSettingArg(v0) {
		reject(a, op, "invalid vote setting")
		return "", "", 0, false
	}
	if len(args) > 1 {
		v1, _ := argValue(args, 1)
		if !validVoteSettingArg(v1) {
			reject(a, op, "invalid vote setting")
			return "", "", 0, false
		}
	}
	copyID := int32(0)
	if id, ok := argInt32(args, 0); ok {
		copyID = id
	}
	difficult, rewardMethod, _ := voteSettingOf(args)
	return difficult, rewardMethod, copyID, true
}

// voteSettingOf 从 999 的 wire 值里取起票副本参数 (difficult, reward_method)。
// 主形状：args[0] 是 map[string]interface{}；兼容形状：[]interface{}{difficult, reward_method}。
func validVoteSettingArg(v interface{}) bool {
	switch x := v.(type) {
	case nil, int32:
		return true
	case map[string]interface{}:
		for _, key := range []string{"difficult", "reward_method"} {
			if raw, ok := x[key]; ok {
				s, ok := raw.(string)
				if !ok || len(s) > 64 {
					return false
				}
			}
		}
		return true
	case []interface{}:
		if len(x) == 0 || len(x) > 4 {
			return false
		}
		for _, raw := range x {
			s, ok := raw.(string)
			if !ok || len(s) > 64 {
				return false
			}
		}
		return true
	}
	return false
}

func voteSettingOf(args []interface{}) (string, string, bool) {
	if len(args) == 0 || args[0] == nil {
		return "", "", false
	}
	switch v := args[0].(type) {
	case map[string]interface{}:
		d, _ := v["difficult"].(string)
		r, _ := v["reward_method"].(string)
		return d, r, d != "" || r != ""
	case []interface{}:
		if len(v) >= 2 {
			d, _ := v[0].(string)
			r, _ := v[1].(string)
			return d, r, d != "" || r != ""
		}
	}
	return "", "", false
}

// shajieInt32 把协议里可能出现的整数表示统一成 int32（兼容历史解析路径）。
func shajieInt32(v interface{}) (int32, bool) {
	switch n := v.(type) {
	case int32:
		return n, true
	case int:
		return int32(n), true
	case int64:
		return int32(n), true
	case uint32:
		return int32(n), true
	case float64:
		return int32(n), true
	}
	return 0, false
}
