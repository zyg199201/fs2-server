package fs2server

// fighthandler_internal_test.go —— ActionHandler 注册表与空过 handler 的单测（Task 3.1）。

import (
	"strings"
	"testing"
)

// TestActionHandlersCoverWhitelist 注册表键集合必须与 325 白名单十值完全一致，
// 防止后续增删指令时两边漂移。
func TestActionHandlersCoverWhitelist(t *testing.T) {
	if len(actionHandlers) != len(fightCmdWhitelist) {
		t.Fatalf("注册表键数 %d 与白名单键数 %d 不一致", len(actionHandlers), len(fightCmdWhitelist))
	}
	for k := range fightCmdWhitelist {
		if _, ok := actionHandlers[k]; !ok {
			t.Errorf("白名单指令 %q 未注册 handler", k)
		}
	}
	for k := range actionHandlers {
		if !fightCmdWhitelist[k] {
			t.Errorf("注册表指令 %q 不在白名单内", k)
		}
	}
}

// TestHoldResolveEmpty hold/auto 空过：返回零 CastPlan、无 error，
// 消费方（T4.2 回合引擎）据此跳过施法流、回合照常推进。
func TestHoldResolveEmpty(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"hold", "auto"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err != nil {
			t.Errorf("%s Resolve 返回 error: %v", action, err)
		}
		if len(plans) != 0 {
			t.Errorf("%s Resolve 应返回零 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// TestPassThroughHandlersEmpty item/summon/catch 空过：返回零 CastPlan、无 error。
func TestPassThroughHandlersEmpty(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"item", "summon", "catch"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err != nil {
			t.Errorf("%s Resolve 返回 error: %v", action, err)
		}
		if len(plans) != 0 {
			t.Errorf("%s Resolve 应返回零 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// TestStubHandlersReturnError attack/skill/defense/escape/fabao 的真 handler
// 属 T3.2/T3.3/T3.4，注册表暂放占位：必须返回 error，防止接线后静默空过。
// fabao 最终复用 skillHandler（T3.3），替换前同样占位。
func TestStubHandlersReturnError(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"attack", "skill", "defense", "escape", "fabao"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err == nil {
			t.Errorf("%s 占位 handler 应返回 error，实际 nil", action)
		} else if !strings.Contains(err.Error(), "未实现") {
			t.Errorf("%s 占位错误信息应说明未实现，实际 %q", action, err.Error())
		}
		if len(plans) != 0 {
			t.Errorf("%s 占位 handler 返回 error 时不应有 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}
