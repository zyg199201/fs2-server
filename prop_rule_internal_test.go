package fs2server

import "testing"

func TestPropRuleLoad(t *testing.T) {
	if err := LoadPropRule(); err != nil {
		t.Fatalf("LoadPropRule: %v", err)
	}
	cases := []struct {
		name string
		want int32
	}{
		{"iAttack", 27},
		{"iHpMax", 25},
		{"iWuliBaojiji", 17},
	}
	for _, c := range cases {
		got, ok := PropNameToID(c.name)
		if !ok {
			t.Fatalf("PropNameToID(%q) 未找到", c.name)
		}
		if got != c.want {
			t.Errorf("PropNameToID(%q)=%d want %d", c.name, got, c.want)
		}
		if name := PropIDToName(got); name != c.name {
			t.Errorf("PropIDToName(%d)=%q want %q", got, name, c.name)
		}
	}
}
