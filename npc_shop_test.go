package fs2server

import (
	"encoding/binary"
	"testing"
)

// TestNPCShopConfigLoads 校验药店配置可加载且按 NPC 名匹配。
func TestNPCShopConfigLoads(t *testing.T) {
	shop := NPCShopForName("药店老板 ")
	if shop == nil {
		t.Fatal("未匹配到药店老板")
	}
	if shop.SectionID != 5019 {
		t.Fatalf("section_id=%d want 5019", shop.SectionID)
	}
	if len(shop.Tabs) == 0 || len(shop.Goods) < 10 {
		t.Fatalf("配置异常 tabs=%d goods=%d", len(shop.Tabs), len(shop.Goods))
	}
	if _, good, ok := FindNPCShopGood(5019, "YP01003"); !ok || good.Price <= 0 {
		t.Fatalf("YP01003 未配置或价格非法: %+v", good)
	}
	if _, _, ok := FindNPCShopGood(5019, "NOT_EXIST"); ok {
		t.Fatal("不存在的商品不应命中")
	}
}

// TestDrugstoreMenuHasShopOption 药店菜单必须包含「购买药品」并绑定 shop 动作。
func TestDrugstoreMenuHasShopOption(t *testing.T) {
	m := NPCMenuFor(1, NPC{Name: "药店老板 ", Icon: 31027})
	for i, opt := range m.Options {
		if opt.Text == "购买药品" {
			if i >= len(m.Actions) || m.Actions[i].Kind != "shop" {
				t.Fatalf("购买药品动作未绑定 shop: %+v", m.Actions)
			}
			return
		}
	}
	t.Fatalf("药店菜单缺少购买药品: %+v", m.Options)
}

// TestBuildNPCGoodsListStructure 校验 804 的字段顺序与内容。
func TestBuildNPCGoodsListStructure(t *testing.T) {
	shop := NPCShopForName("药店老板")
	if shop == nil {
		t.Fatal("未匹配到药店老板")
	}
	pkt := BuildNPCGoodsList(777, shop)
	if len(pkt) < 16 {
		t.Fatalf("包太短: %d", len(pkt))
	}
	if pid := binary.LittleEndian.Uint32(pkt[0:4]); pid != 804 {
		t.Fatalf("pid=%d want 804", pid)
	}
	off := 4
	if npcID := readI32(pkt, off); npcID != 777 {
		t.Fatalf("npc_id=%d want 777", npcID)
	}
	off += 4
	tabCount := int(readI32(pkt, off))
	off += 4
	for i := 0; i < tabCount; i++ {
		l := int(readI32(pkt, off))
		off += 4 + l
	}
	if cur := readI32(pkt, off); cur != 1 {
		t.Fatalf("curpage=%d want 1", cur)
	}
	off += 4
	goodsCount := int(readI32(pkt, off))
	off += 4
	if goodsCount != len(shop.Goods) {
		t.Fatalf("goods=%d want %d", goodsCount, len(shop.Goods))
	}
	// 第一个商品：cType/pos/amount/price_type/price
	l := int(readI32(pkt, off))
	off += 4
	firstType := string(pkt[off : off+l])
	off += l
	if firstType != shop.Goods[0].CType {
		t.Fatalf("first cType=%s want %s", firstType, shop.Goods[0].CType)
	}
	if pos := readI32(pkt, off); pos != shop.Goods[0].Pos {
		t.Fatalf("pos=%d want %d", pos, shop.Goods[0].Pos)
	}
	off += 4
	if amount := readI32(pkt, off); amount != shop.Goods[0].Amount {
		t.Fatalf("amount=%d want %d", amount, shop.Goods[0].Amount)
	}
	if ptype := readI32(pkt, off+4); ptype != shop.Goods[0].PriceType {
		t.Fatalf("price_type=%d want %d", ptype, shop.Goods[0].PriceType)
	}
	if price := readI32(pkt, off+8); int64(price) != shop.Goods[0].Price {
		t.Fatalf("price=%d want %d", price, shop.Goods[0].Price)
	}
}
