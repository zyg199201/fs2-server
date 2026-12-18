package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

func TestPropRuleLoad(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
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
		got, ok := config.PropNameToID(c.name)
		if !ok {
			t.Fatalf("config.PropNameToID(%q) 未找到", c.name)
		}
		if got != c.want {
			t.Errorf("config.PropNameToID(%q)=%d want %d", c.name, got, c.want)
		}
		if name := config.PropIDToName(got); name != c.name {
			t.Errorf("config.PropIDToName(%d)=%q want %q", got, name, c.name)
		}
	}
}
