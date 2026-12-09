package fs2server

import "testing"

func TestCurriedFuncEval(t *testing.T) {
	sc := map[string]uint64{"iAttack": 500, "iQiangdi": 300, "iQiangshui": 400, "iQiangfeng": 200, "iQianghuo": 100}
	cases := map[string]uint64{
		"MAX5(#k(iAttack))(#k(iQiangdi))(#k(iQiangfeng))(#k(iQianghuo))(#k(iQiangshui))": 500,
		"MAX4(#k(iQiangdi))(#k(iQiangshui))(#k(iQiangfeng))(#k(iQianghuo))*0.5":          200,
		"MIN2(#k(iAttack))(120)":       120,
		"(2+MIN2(#k(iAttack))(120))^2": 14884,
	}
	for fm, want := range cases {
		v, err := evalSkillExpr(fm, sc)
		if err != nil || v != want {
			t.Errorf("%s => %d,%v want %d", fm, v, err, want)
		}
	}
}
