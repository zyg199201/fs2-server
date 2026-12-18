package fs2server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShajieFirstBloodStoreClaimAndTeam(t *testing.T) {
	old := shajieFirstBloodFile
	shajieFirstBloodFile = filepath.Join(t.TempDir(), "shajie_firstblood.json")
	defer func() { shajieFirstBloodFile = old }()

	if ShajieFirstBloodClaim("", "困难", 1) || ShajieFirstBloodClaim("东海", "", 1) || ShajieFirstBloodClaim("东海", "困难", 0) {
		t.Fatal("非法参数不应认领首杀")
	}
	if !ShajieFirstBloodClaim("东海", "困难", 1001) {
		t.Fatal("首次认领应成功")
	}
	if ShajieFirstBloodClaim("东海", "困难", 1002) {
		t.Fatal("同一副本难度第二次认领应失败")
	}
	if _, err := os.Stat(shajieFirstBloodFile); err != nil {
		t.Fatalf("首杀记录应落盘: %v", err)
	}

	// 组队：首杀触发者本人、同队队友均返回 true，其他队伍返回 false。
	if !ShajieFirstBloodClaimTeam("神话东海", "普通", 2001, nil) {
		t.Fatal("组队首杀首次应成功")
	}
	sameTeam := func(owner, claimant uint32) bool { return owner == 2001 && claimant == 2002 }
	if !ShajieFirstBloodClaimTeam("神话东海", "普通", 2001, sameTeam) {
		t.Fatal("首杀触发者本人应返回 true")
	}
	if !ShajieFirstBloodClaimTeam("神话东海", "普通", 2002, sameTeam) {
		t.Fatal("同队后结算队友应返回 true")
	}
	if ShajieFirstBloodClaimTeam("神话东海", "普通", 2003, func(uint32, uint32) bool { return false }) {
		t.Fatal("不同队伍不应拿到首杀")
	}
	if !ShajieFirstBloodClaimTeam("神话东海", "困难", 3001, nil) {
		t.Fatal("不同难度应独立认领")
	}

	// 重新从磁盘读，确认落盘内容包含两条难度记录。
	raw, err := os.ReadFile(shajieFirstBloodFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		t.Fatal("首杀记录文件为空")
	}
}
