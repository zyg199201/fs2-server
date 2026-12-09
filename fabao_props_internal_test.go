package fs2server

import "testing"

// fabao_props_internal_test.go —— 1098/1099/1096/1097 值构造函数守卫。

func pairValue(t *testing.T, pairs []interface{}, key int32) int32 {
	t.Helper()
	for _, item := range pairs {
		m, ok := item.(map[string]interface{})
		if !ok {
			t.Fatalf("属性项类型=%T", item)
		}
		if k, _ := m["iKey"].(int32); k == key {
			v, ok := m["iValue"].(int32)
			if !ok {
				t.Fatalf("iValue 类型=%T", m["iValue"])
			}
			return v
		}
	}
	t.Fatalf("缺少 iKey=%d：%v", key, pairs)
	return 0
}

func TestBuildFabaoInfoValues(t *testing.T) {
	v := BuildFabaoInfoValues(103)
	if len(v) != 1 || v[0] != int32(103) {
		t.Fatalf("1098 values=%v want [103]", v)
	}
}

func TestBuildFabaoIPropValues(t *testing.T) {
	f := NewFabaoInstance(101)
	f.FabaoID = 101
	f.Pos = 0 // 0 必须兜底为 1
	f.Jingjie = 3
	f.Props = map[int32]int32{FabaoPropNameToID("iAttack"): 1200}

	v := BuildFabaoIPropValues(&f)
	if len(v) != 2 || v[0] != int32(101) {
		t.Fatalf("1099 头部=%v", v)
	}
	pairs, ok := v[1].([]interface{})
	if !ok {
		t.Fatalf("1099 第 2 参类型=%T", v[1])
	}
	posKey := FabaoPropNameToID("iPos")
	jjKey := FabaoPropNameToID("iJingjie")
	fightKey := FabaoPropNameToID("iFightPoint")
	if posKey <= 0 || jjKey <= 0 || fightKey <= 0 {
		t.Fatalf("属性下标反查失败：iPos=%d iJingjie=%d iFightPoint=%d", posKey, jjKey, fightKey)
	}
	if got := pairValue(t, pairs, posKey); got != 1 {
		t.Fatalf("iPos=%d want=1（0 位号兜底）", got)
	}
	if got := pairValue(t, pairs, jjKey); got != 3 {
		t.Fatalf("iJingjie=%d want=3", got)
	}
	if got := pairValue(t, pairs, FabaoPropNameToID("iAttack")); got != 1200 {
		t.Fatalf("iAttack=%d want=1200", got)
	}
	if got := pairValue(t, pairs, fightKey); got <= 0 {
		t.Fatalf("iFightPoint=%d want>0", got)
	}

	// nil 实例也不 panic。
	if v := BuildFabaoIPropValues(nil); len(v) != 2 || v[0] != int32(0) {
		t.Fatalf("nil 实例 values=%v", v)
	}
}

func TestBuildFabaoCPropValues(t *testing.T) {
	fazhouKey := FabaoPropNameToID("cFazhou")
	if fazhouKey <= 0 {
		t.Fatal("fabao_prop_rule 缺少 cFazhou")
	}
	v := BuildFabaoCPropValues(104, fazhouKey, "定海法阵")
	if len(v) != 2 || v[0] != int32(104) {
		t.Fatalf("1096 values=%v", v)
	}
	arr, ok := v[1].([]interface{})
	if !ok || len(arr) != 1 {
		t.Fatalf("1096 第 2 参=%T %v", v[1], v[1])
	}
	m := arr[0].(map[string]interface{})
	if m["iKey"] != fazhouKey || m["cValue"] != "定海法阵" {
		t.Fatalf("1096 cprop=%v", m)
	}
}

func TestBuildFabaoFazhenValues(t *testing.T) {
	slot := NewFazhenSlot(2)
	slot.Props[1] = 7
	v := BuildFabaoFazhenValues(101, &slot)
	if len(v) != 2 || v[0] != int32(101) {
		t.Fatalf("1097 values=%v", v)
	}
	info, ok := v[1].(map[string]interface{})
	if !ok {
		t.Fatalf("1097 第 2 参类型=%T", v[1])
	}
	if info["iFazhen"] != int32(2) {
		t.Fatalf("iFazhen=%v want=2", info["iFazhen"])
	}
	pairs := info["KeyValuePair"].([]interface{})
	if got := pairValue(t, pairs, 1); got != 7 {
		t.Fatalf("槽属性 iValue=%d want=7", got)
	}

	// nil 槽兜底为空属性。
	info = BuildFabaoFazhenValues(101, nil)[1].(map[string]interface{})
	if info["iFazhen"] != int32(0) || len(info["KeyValuePair"].([]interface{})) != 0 {
		t.Fatalf("nil 槽=%v", info)
	}
}
