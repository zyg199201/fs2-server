package fs2server

// 场景阻挡图（可走位图）。
//
// 数据来自 `map.db` 里的 `<scene>.fsm.block`，已由 `fsdb.exe extract` 导出到
// `data/block/`（76 个场景，共 2.18MB）。文件布局：
//
//	off 0   "0.4B"      4B   魔数
//	off 4   i32 格宽    4B
//	off 8   i32 格高    4B
//	off 12  w*h 字节    每格 1 字节，ASCII '0' = 可走，'1' = 阻挡
//
// 1002 = 707×432 = 305,424 格，文件 305,436B，一字节不多。
//
// 和 scenegrid.go 的分工：scenegrid 只管「格网尺寸 + 硬边界」（数据一条 76 项的表），
// 这里管「逐格能不能站」。边界检查仍然保留，因为阻挡图缺失时它是唯一的兜底。
//
// 缺文件时**放行**（返回 true）：宁可让玩家走通，也不能因为资源没导出就把人卡死在场景里。

import (
	"log"
	"os"
	"path/filepath"
	"sync"
)

type walkGrid struct {
	w, h int32
	// bits[y*w+x] == 0 表示可走
	bits []byte
}

var (
	walkMu    sync.RWMutex
	walkCache = map[int32]*walkGrid{}
	// 已经报过「没有这个场景的阻挡图」的场景，避免每包刷日志
	walkMissed = map[int32]bool{}
)

// WalkGridDir 是阻挡图目录，可用 FS2_BLOCK_DIR 覆盖。
func WalkGridDir() string {
	if v := os.Getenv("FS2_BLOCK_DIR"); v != "" {
		return v
	}
	return filepath.Join("data", "block")
}

// loadWalkGrid 懒加载一个场景的阻挡图；失败返回 nil（缓存 nil 结果避免反复读盘）。
func loadWalkGrid(scene int32) *walkGrid {
	walkMu.RLock()
	if g, ok := walkCache[scene]; ok {
		walkMu.RUnlock()
		return g
	}
	walkMu.RUnlock()

	name := filepath.Join(WalkGridDir(), itoaI32(scene)+".fsm.block")
	b, err := os.ReadFile(name)
	var g *walkGrid
	if err != nil {
		if !walkMissed[scene] {
			walkMissed[scene] = true
			log.Printf("[walk] 场景 %d 没有阻挡图（%s），玩家移动不做碰撞判定", scene, name)
		}
	} else if len(b) < 12 || string(b[0:4]) != "0.4B" {
		log.Printf("[walk] 场景 %d 阻挡图魔数不对（%d 字节），忽略", scene, len(b))
	} else {
		w := readI32(b, 4)
		h := readI32(b, 8)
		n := int(w) * int(h)
		if w <= 0 || h <= 0 || len(b) < 12+n {
			log.Printf("[walk] 场景 %d 阻挡图尺寸不符：%dx%d 需要 %d 字节，实际 %d", scene, w, h, 12+n, len(b))
		} else {
			bits := make([]byte, n)
			for i := 0; i < n; i++ {
				// '0' = 可走；其余当阻挡（防御未来格式微调）
				if b[12+i] != '0' {
					bits[i] = 1
				}
			}
			g = &walkGrid{w: w, h: h, bits: bits}
			walkable := 0
			for _, v := range bits {
				if v == 0 {
					walkable++
				}
			}
			log.Printf("[walk] 场景 %d 阻挡图 %dx%d，可走 %d / %d 格（%.1f%%）",
				scene, w, h, walkable, n, float64(walkable)*100/float64(n))
		}
	}

	walkMu.Lock()
	walkCache[scene] = g
	walkMu.Unlock()
	return g
}

// Walkable 判断某格能不能站。出界 = 不能；没有阻挡图 = 能（放行）。
func Walkable(scene, x, y int32) bool {
	g := loadWalkGrid(scene)
	if g == nil {
		return true
	}
	if x < 0 || y < 0 || x >= g.w || y >= g.h {
		return false
	}
	return g.bits[int(y)*int(g.w)+int(x)] == 0
}

// resetWalkCache 清空阻挡图缓存（单测用）。
//
// 单测要验证的是「积分口径」，不该被真实地图数据影响：同一批坐标在
// `data/block/1002.fsm.block` 里可能正好是墙，测试就会莫名其妙「一步没走」。
// 需要干净环境的测试先 `t.Setenv("FS2_BLOCK_DIR", t.TempDir())` 再调它。
func resetWalkCache() {
	walkMu.Lock()
	walkCache = map[int32]*walkGrid{}
	walkMissed = map[int32]bool{}
	walkMu.Unlock()
}

// AdvanceWalkable 从 (x,y) 沿 (sx,sy) 逐格推进，撞到阻挡就停在那之前。
//
// 为什么必须逐格：`applyMovePath` 算出的是一个净位移（比如 dt=1s 时 6 格），
// 如果直接加到坐标上，中间隔着墙也会穿过去。原版客户端自己带碰撞，服务端
// 这一步是为了「改包也不能穿墙」。
//
// 走法用整数 Bresenham：主轴每步必走，副轴按比例穿插，斜向时一步同时走两轴
// （8 向移动的真实形态）。这样 6 格的斜向位移不会退化成 6 次纯对角跳。
func AdvanceWalkable(scene, x, y, sx, sy int32) (int32, int32) {
	ax, ay := absI32(sx), absI32(sy)
	major := ax
	if ay > major {
		major = ay
	}
	if major == 0 {
		return x, y
	}
	minor := ax
	if ay < minor {
		minor = ay
	}
	err := int32(0)
	for i := int32(0); i < major; i++ {
		var ddx, ddy int32
		if ax >= ay {
			ddx = signI32(sx)
		} else {
			ddy = signI32(sy)
		}
		err += minor
		if err >= major {
			err -= major
			if ax >= ay {
				ddy = signI32(sy)
			} else {
				ddx = signI32(sx)
			}
		}
		nx, ny := x+ddx, y+ddy
		// 对角一步要拆成两小步判：直接判 (x+ddx, y+ddy) 会**穿过墙角** ——
		// 比如 (320,208) 是墙、(321,209) 是地面，从 (320,209) 斜走到 (321,208)
		// 就会从墙的角上挤过去。实测客户端按分离轴走不会穿，服务端这么跳就会
		// 把存档写进阻挡格 (321,208)。
		if ddx != 0 && ddy != 0 {
			okX := Walkable(scene, x+ddx, y)
			okY := Walkable(scene, x, y+ddy)
			if !okX || !okY {
				// 对角被挡：退化成能走的那一轴，与客户端「分离轴滑墙」同一语义。
				// 不退化的后果实测过：客户端贴着墙角沿 x 滑出去，服务端按对角判
				// 一步都走不动，两边位置直接分家。
				if okX {
					x += ddx
					continue
				}
				if okY {
					y += ddy
					continue
				}
				break
			}
		}
		if !Walkable(scene, nx, ny) {
			break
		}
		x, y = nx, ny
	}
	return x, y
}
