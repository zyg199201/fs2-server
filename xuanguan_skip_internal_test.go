package fs2server

import (
	"testing"
)

// TestCanSkipLevel 测试跳层验证
func TestCanSkipLevel(t *testing.T) {
	tests := []struct {
		name        string
		bestLevel   int32
		currentLvl  int32
		targetLevel int32
		yuanbao     uint64
		wantErr     bool
		errMsg      string
	}{
		{
			name:        "正常跳层",
			bestLevel:   10,
			currentLvl:  5,
			targetLevel: 8,
			yuanbao:     100,
			wantErr:     false,
		},
		{
			name:        "跳过未挑战层",
			bestLevel:   10,
			currentLvl:  5,
			targetLevel: 15,
			yuanbao:     100,
			wantErr:     true,
			errMsg:      "不能跳过未挑战的层",
		},
		{
			name:        "元宝不足",
			bestLevel:   10,
			currentLvl:  5,
			targetLevel: 10,
			yuanbao:     5,
			wantErr:     true,
			errMsg:      "元宝不足",
		},
		{
			name:        "目标层低于当前层",
			bestLevel:   10,
			currentLvl:  5,
			targetLevel: 3,
			yuanbao:     100,
			wantErr:     true,
			errMsg:      "目标层必须高于当前层",
		},
		{
			name:        "目标层等于当前层",
			bestLevel:   10,
			currentLvl:  5,
			targetLevel: 5,
			yuanbao:     100,
			wantErr:     true,
			errMsg:      "目标层必须高于当前层",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &PlayerState{
				UID: 1,
				XuanGuanState: XuanGuanState{
					XuanGuanBestLevel: tt.bestLevel,
					XuanGuanLevel:     tt.currentLvl,
				},
				Yuanbao: tt.yuanbao,
			}

			err := canSkipLevel(st, tt.targetLevel)
			if tt.wantErr {
				if err == nil {
					t.Errorf("期望错误 '%s'，但没返回错误", tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("期望成功，但返回错误: %v", err)
				}
			}
		})
	}
}

// TestDoSkipLevel 测试执行跳层
func TestDoSkipLevel(t *testing.T) {
	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	st := &PlayerState{
		UID: 1,
		XuanGuanState: XuanGuanState{
			XuanGuanBestLevel: 10,
			XuanGuanLevel:     5,
		},
		Yuanbao: 100,
	}
	sess.actor = &PlayerActor{UID: 1, State: st}

	initialYuanbao := st.Yuanbao
	targetLevel := int32(10)

	err := doSkipLevel(sess, targetLevel)
	if err != nil {
		t.Fatalf("跳层失败: %v", err)
	}

	// 验证层数更新
	if st.XuanGuanLevel != targetLevel {
		t.Errorf("层数应更新为%d，实际: %d", targetLevel, st.XuanGuanLevel)
	}

	// 验证元宝扣除（5层 = 1组 = 10元宝）
	expectedCost := uint64(10)
	if st.Yuanbao != initialYuanbao-expectedCost {
		t.Errorf("元宝应扣除%d，期望剩余%d，实际: %d", expectedCost, initialYuanbao-expectedCost, st.Yuanbao)
	}
}
