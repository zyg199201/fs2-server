# 主线 324 节点全通实施计划（P1）

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把客户端任务表里的全部主线节点（16 个章回、去重后 324 个）通过 `cmd/questgen` 生成为服务端可跑的任务分片配置，并让每个节点都能在游戏里被接到、做到、交掉。

**Architecture:** 新增独立包 `questgen`（纯函数 + 可注入 FS），把「客户端任务表 → Node → Step → 分片 JSON」这条流水线拆成 extract / bind / synth / emit 四步，每步都有单测；服务端 `loadQuestConfigFromFS` 改为「legacy `quest_config.json` + `embed/data/quests/*.json` 分片」合并加载；NPC 侧用「文案点名 → 剧本 NPC → 本章任务使者/告示牌」三级挂载保证 100% 可达。

**Tech Stack:** Go 1.26（模块 `fs2server`）、`encoding/json`、`testing/fstest`、`embed`、msgpack（存档，不改）。

**Spec:** `docs/superpowers/specs/2026-12-13-quest-system-full-design.md`（§3 约束、§4 内容模型、§6 P1 范围）

## Global Constraints

- 只在 `feature/go-content-chain` 分支提交；每个任务独立提交，只 `git add` 本任务文件。
- 测试一律包内白盒：`package fs2server` 或 `package questgen`，文件名 `*_internal_test.go`，跑 `go test ./ -run <Name> -count=1`。
- 客户端任务表的 id 是权威：分片里的 `id` 必须与 `fs2_emu_dev/data/tasks.json` 的 key 完全一致，`client_known` 一律 `true`（这些 id 客户端本地表都有），因此**不得**对这些节点下发 471。
- 奖励（`reward.exp/money/items`）必须逐字取自客户端表，不得自造。
- 主线节点不可放弃（`cancelable` 缺省 false）。
- 任何生成物都必须可重生成：`go run ./cmd/questgen -out embed/data/quests` 重跑后 `git diff` 为空。
- 不得修改客户端任务表与 `embed/data/npcs.json`；生成器只读它们。

## Review Focus

- **同名不同 id**：客户端 750 行主线里同一（章回,任务名）有多个 id（跨版本等价组）。生成器若按 id 逐个产出，会出现「同一段剧情要打两遍」。必须按（章回,任务名）去重，组内以 `jq_new` 族为基准，缺的才用等价组补。
- **章回名脏数据**：存在 `【四章二回]】` 这类全角/半角混写的类别名，去重前必须归一，否则同一章回会被拆成两个。
- **文案点名的 NPC 不在锚定场景**：背景里提到「姜子牙」，但本章锚定场景里没有这个 NPC 实体。必须降级到该场景的任务使者，不能生成一个玩家点不到的 `talk_npc`。
- **链尾/链头**：324 节点必须串成一条完整链（每章回内按客户端 M 号排序，章回之间首尾相接），任何 `next` 指向不存在的 id 都会让玩家卡死。
- **等级门槛**：全 1 级会让玩家在新手期就接到四章的任务；必须按章回递增，且不能超过当前内容可达到的等级（1→60 区间，17 档）。

---

### Task 1: questgen 骨架与主线节点抽取

**Files:**
- Create: `questgen/extract.go`
- Create: `questgen/extract_internal_test.go`
- Create: `cmd/questgen/main.go`

**Interfaces:**
- Produces:
  - `type ClientTask struct { ID, Name, Category, Background string; Exp, Money int32; Items []string }`
  - `func NormalizeChapter(category string) string`（只归一括号：`【四章二回]】X` → `【四章二回】X`；保留章回名，因为 `【二章二回】妲己怒伤西岐城` 与 `【二章二回】哪咤闹东海` 是两个不同章回；不含「章/回」的返回 `""`）
  - `func IsMainLine(category string) bool`（`NormalizeChapter` 非空的即主线）
  - `type Node struct { Chapter string; Order int; ID string; Name string; Background string; EquivIDs []string; Exp, Money int32; Items []string }`
  - `func ExtractNodes(tasks map[string]ClientTask) []Node`（按章回分组、按（章回,名）去重、章回内按 M 号排序）
- `cmd/questgen/main.go` 只做参数解析与调用，不含逻辑。

- [ ] **Step 1: 写失败测试**

```go
func TestNormalizeChapter(t *testing.T) {
	cases := map[string]string{
		"【一章一回】商纣无道民生怨":  "【一章一回】商纣无道民生怨",
		"【四章二回]】姜子牙一上昆仑": "【四章二回】姜子牙一上昆仑",
		"【常规任务】":          "",
		"新手指引":            "",
	}
	for in, want := range cases {
		if got := NormalizeChapter(in); got != want {
			t.Fatalf("NormalizeChapter(%q)=%q want %q", in, got, want)
		}
	}
}

func TestExtractNodesDedupesAndOrders(t *testing.T) {
	tasks := map[string]ClientTask{
		"jq_newM005": {ID: "jq_newM005", Name: "[主线]甲", Category: "【一章一回】商纣无道民生怨"},
		"cg_xM0005":  {ID: "cg_xM0005", Name: "[主线]甲", Category: "【一章一回】商纣无道民生怨"},
		"jq_newM015": {ID: "jq_newM015", Name: "[主线]乙", Category: "【一章一回】商纣无道民生怨"},
		"jq_newM016": {ID: "jq_newM016", Name: "[主线]丙", Category: "【一章二回】伯邑考为情赴商"},
		"cg_side":    {ID: "cg_side", Name: "[支线]丁", Category: "【支线剧情】"},
	}
	nodes := ExtractNodes(tasks)
	if len(nodes) != 3 {
		t.Fatalf("应得 3 个节点，实得 %d: %+v", len(nodes), nodes)
	}
	if nodes[0].ID != "jq_newM005" || len(nodes[0].EquivIDs) != 1 || nodes[0].EquivIDs[0] != "cg_xM0005" {
		t.Fatalf("去重应保留 jq_new 基准并按 M 号排序: %+v", nodes[0])
	}
	if nodes[1].ID != "jq_newM015" || nodes[2].Chapter != "【一章二回】伯邑考为情赴商" {
		t.Fatalf("章回划分错误: %+v", nodes)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./questgen -run 'TestNormalizeChapter|TestExtractNodes' -count=1`
Expected: FAIL（`undefined: NormalizeChapter`）

- [ ] **Step 3: 实现**

`NormalizeChapter`：正则 `^【(.+?章.+?回)[】\]]】?` 取捕获组再拼 `【group】`；先把 `]】`、`】]`、`]】` 统一成 `】`。
`ExtractNodes`：只保留 `IsMainLine`；分组键 `chapter+"|"+name`；组内按「id 前缀优先级 `jq_new` > 其它」选基准，其余进 `EquivIDs`（升序）；`Order` 取基准 id 末尾数字（`jq_newM015` → 15，非数字按 0）；输出按（章回首次出现顺序，`Order` 升序）稳定排序。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./questgen -run 'TestNormalizeChapter|TestExtractNodes' -count=1`
Expected: PASS

- [ ] **Step 5: 用真实数据核对规模**

`cmd/questgen` 加子命令 `-stats`：读 `../fs2_emu_dev/data/tasks.json`，打印章回数与节点数。
Run: `go run ./cmd/questgen -stats`
Expected: `chapters=16 nodes=324`（未归一时会看到 17 个章回/325 节点：`[】` 脏括号各占一个、`【三章三回】 斩…` 多一个空格，说明脏类别名没合上）

- [ ] **Step 6: 提交**

```bash
git add questgen/extract.go questgen/extract_internal_test.go cmd/questgen/main.go
git commit -m "questgen: 主线节点抽取与章回归一"
```

---

### Task 2: 步骤合成（文案 → 三步模板）

**Files:**
- Create: `questgen/steps.go`
- Create: `questgen/steps_internal_test.go`

**Interfaces:**
- Consumes: Task 1 的 `Node`
- Produces:
  - `type Step struct { Kind string; NPCScene int32; NPCName string; Hint string; Scene, X, Y int32; EnemyID, EnemyName string; EnemyCount, FightHP int32; ItemID string; Count int32 }`（JSON tag 与服务端 `QuestStepCfg` 完全一致）
  - `type NPCRef struct { ID int32; Scene int32; Name, SubType string; X, Y int32 }`
  - `func BindNPC(n Node, pool []NPCRef, anchor int32) (giver NPCRef, target NPCRef)`（三级挂载）
  - `func SynthesizeSteps(n Node, giver, target NPCRef, anchor int32) []Step`
- 规则（写死在实现里，测试逐条锁定）：
  1. 首步 `talk_npc` = giver；末步 `talk_npc` = target；两端同名时仍保留两步（客户端按步推进）。
  2. 背景/名字含 `妖|怪|魔|杀|斩|战|斗|击` → 中间插 `fight`（`enemy_count` 3，`fight_hp` 220，`enemy_name` 取文案里第一个「的X」或 `妖物`）。
  3. 背景/名字含 `寻|找|取|采|收集|带回` → 中间插 `collect`（`item_id` 取 `rw` 系列占位 `RW01`，`count` 2）。
  4. 背景含地名且地名能落到锚定场景 → 中间插 `travel` 到锚点；否则不插。
  5. 中间步最多 2 个（fight 优先于 collect，travel 排最后），保证单节点可玩时长 ≤ 3 分钟。

- [ ] **Step 1: 写失败测试**

```go
func TestSynthesizeStepsFightTemplate(t *testing.T) {
	giver := NPCRef{ID: 4, Scene: 1002, Name: "姬发"}
	target := NPCRef{ID: 321, Scene: 1002, Name: "西岐告示牌"}
	n := Node{ID: "jq_newM020", Name: "[主线]斩妖除魔", Background: "去杀了那只作乱的妖怪，再回来复命。"}
	steps := SynthesizeSteps(n, giver, target, 1002)
	if len(steps) != 3 {
		t.Fatalf("应得 3 步，实得 %d: %+v", len(steps), steps)
	}
	if steps[0].Kind != "talk_npc" || steps[0].NPCName != "姬发" {
		t.Fatalf("首步应找接取人: %+v", steps[0])
	}
	if steps[1].Kind != "fight" || steps[1].EnemyCount < 1 {
		t.Fatalf("中间应是 fight: %+v", steps[1])
	}
	if steps[2].Kind != "talk_npc" || steps[2].NPCName != "西岐告示牌" {
		t.Fatalf("末步应找交付人: %+v", steps[2])
	}
}

func TestBindNPCFallsBackToAnchorNPC(t *testing.T) {
	pool := []NPCRef{
		{ID: 4, Scene: 1002, Name: "姬发"},
		{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"},
	}
	n := Node{ID: "jq_newM030", Name: "[主线]去昆仑", Background: "姜子牙让你去昆仑走一趟。"}
	giver, _ := BindNPC(n, pool, 1002)
	if giver.Name != "西岐告示牌" {
		t.Fatalf("点名 NPC 不在锚定场景时应降级到任务使者，实得 %q", giver.Name)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./questgen -run 'TestSynthesizeSteps|TestBindNPC' -count=1`
Expected: FAIL（`undefined: SynthesizeSteps`）

- [ ] **Step 3: 实现**

`BindNPC`：从 `pool` 里先找「`Scene == anchor` 且 `Name` 出现在 `n.Background + n.Name`」的 NPC（多命中取名字长度最长者，避免「姜」误中），giver 与 target 分别用「后 1/3 句」「前 1/3 句」匹配；都失败则取 `anchor` 场景内 `SubType == "常规任务"` 的第一个（无则取该场景任意 NPC，仍无则 `NPCRef{ID:321, Scene:1002, Name:"西岐告示牌"}`）。giver == target 时 target 保持同一个人（客户端允许）。
`SynthesizeSteps`：按上述 5 条规则拼 step 列表。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./questgen -run 'TestSynthesizeSteps|TestBindNPC' -count=1`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add questgen/steps.go questgen/steps_internal_test.go
git commit -m "questgen: 步骤合成与 NPC 三级挂载"
```

---

### Task 3: 章回 → 锚定场景 + 等级曲线

**Files:**
- Create: `questgen/config.go`
- Create: `questgen/config_internal_test.go`

**Interfaces:**
- Produces:
  - `type ChapterCfg struct { Chapter string; Anchor int32; LevelReq, JingjieReq int32 }`
  - `func ChapterConfigs() []ChapterCfg`（16 条，顺序 = 章回推进顺序）
  - `func ChapterOf(chapter string) (ChapterCfg, bool)`
- 具体数值（写进实现，测试锁定首尾与数量）：

| # | 章回（归一后全名） | Anchor | LevelReq | JingjieReq |
| --- | --- | --- | --- | --- |
| 1 | 【一章一回】商纣无道民生怨 | 1001 | 1 | 1 |
| 2 | 【一章二回】伯邑考为情赴商 | 1005 | 5 | 1 |
| 3 | 【一章三回】轩辕坟子牙焚妖 | 1003 | 8 | 1 |
| 4 | 【二章一回】锄奸反商劫法场 | 1005 | 12 | 2 |
| 5 | 【二章二回】妲己怒伤西岐城 | 1002 | 15 | 2 |
| 6 | 【二章二回】哪咤闹东海 | 1006 | 15 | 2 |
| 7 | 【二章三回】明大义文王逐子 | 1002 | 18 | 2 |
| 8 | 【三章一回】陈塘关哪吒重生 | 1006 | 22 | 3 |
| 9 | 【三章二回】渭水文王聘子牙 | 1007 | 25 | 3 |
| 10 | 【三章三回】斩候虎侯爷托孤 | 1008 | 28 | 3 |
| 11 | 【三章四回】拜相父武王即位 | 1002 | 30 | 3 |
| 12 | 【四章一回】姜子牙冰冻岐山 | 1009 | 33 | 4 |
| 13 | 【四章二回】姜子牙一上昆仑 | 1011 | 36 | 4 |
| 14 | 【四章三回】四圣西岐会子牙 | 1002 | 40 | 4 |
| 15 | 【四章四回】姜子牙冰冻岐山 | 1009 | 45 | 5 |
| 16 | 【四章五回】西岐迎战四天王 | 1002 | 50 | 5 |

- [ ] **Step 1: 写失败测试**

```go
func TestChapterConfigsCoverAllSixteen(t *testing.T) {
	cfgs := ChapterConfigs()
	if len(cfgs) != 16 {
		t.Fatalf("章回配置应 16 条，实得 %d", len(cfgs))
	}
	first, _ := ChapterOf("【一章一回】商纣无道民生怨")
	if first.Anchor != 1001 || first.LevelReq != 1 {
		t.Fatalf("首章配置错误: %+v", first)
	}
	last, ok := ChapterOf("【四章五回】西岐迎战四天王")
	if !ok || last.LevelReq != 50 {
		t.Fatalf("末章配置错误: %+v ok=%v", last, ok)
	}
	for i := 1; i < len(cfgs); i++ {
		if cfgs[i].LevelReq < cfgs[i-1].LevelReq {
			t.Fatalf("等级门槛必须单调不减: %d < %d", cfgs[i].LevelReq, cfgs[i-1].LevelReq)
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./questgen -run TestChapterConfigs -count=1`
Expected: FAIL（`undefined: ChapterConfigs`）

- [ ] **Step 3: 实现**

上表逐条写成 `ChapterConfigs()` 的返回值（`Chapter` 用 Task 1 归一后的形式，含 `【】`）。`ChapterOf` 做线性查找，未命中返回 `false`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./questgen -run TestChapterConfigs -count=1`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add questgen/config.go questgen/config_internal_test.go
git commit -m "questgen: 章回锚定场景与等级门槛"
```

---

### Task 4: 生成分片并接入服务端加载

**Files:**
- Create: `questgen/emit.go`
- Create: `questgen/emit_internal_test.go`
- Modify: `quest_config.go`（`loadQuestConfigFromFS` 合并 `embed/data/quests/*.json`）
- Create: `quest_shards_internal_test.go`

**Interfaces:**
- Consumes: Task 1–3 全部
- Produces:
  - `type EmitOptions struct { AnchorPool map[int32][]NPCRef }`
  - `func Emit(nodes []Node, opts EmitOptions) (shards map[string][]byte, err error)`：键是文件名（`main_ch1.json` … `main_ch4.json`），值是该章所有章回节点的 JSON（`{"quests":[...]}`，字段与服务端 `QuestConfig` 一致）
  - 服务端：`loadQuestConfigFromFS` 先读 `embed/data/quest_config.json`，再 `fs.Glob(fsys, "embed/data/quests/*.json")` 逐个合并，重复 id 以分片为准并 `log.Printf` 提示
- 链式规则：同一章内按（章回顺序, Order）串 `prev/next`；章尾 `next` 指向下一章首节点；最后一章尾 `next=""`。
- 节点字段：`client_known=true`、`cancelable=false`、`reward` 取自 `Node`、`level_req/jingjie_req` 取自 Task 3。

- [ ] **Step 1: 写失败测试**

```go
func TestEmitChainsNodes(t *testing.T) {
	nodes := []Node{
		{Chapter: "【一章一回】", Order: 15, ID: "jq_newM015", Name: "甲", Exp: 45},
		{Chapter: "【一章一回】", Order: 16, ID: "jq_newM016", Name: "乙", Money: 35},
		{Chapter: "【一章二回】", Order: 1, ID: "jq_newM200", Name: "丙"},
	}
	shards, err := Emit(nodes, EmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(shards) != 1 {
		t.Fatalf("一章应产出一个分片，实得 %d", len(shards))
	}
	var doc struct{ Quests []map[string]interface{} `json:"quests"` }
	if err := json.Unmarshal(shards["main_ch1.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Quests[0]["next"] != "jq_newM016" || doc.Quests[1]["prev"] != "jq_newM015" {
		t.Fatalf("链未串起来: %+v", doc.Quests)
	}
	if doc.Quests[2]["prev"] != "jq_newM016" {
		t.Fatalf("章回之间应首尾相接: %+v", doc.Quests[2])
	}
	if doc.Quests[0]["client_known"] != true {
		t.Fatalf("主线分片必须 client_known=true")
	}
}

func TestLoadQuestConfigMergesShards(t *testing.T) {
	resetQuestConfigForTest()
	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{Data: []byte(`{"quests":[]}`)},
		"embed/data/quests/main_ch1.json": &fstest.MapFile{Data: []byte(
			`{"quests":[{"id":"jq_newM900","name":"碎片","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1,"money":0,"items":[]}}]}`)},
	}
	if _, err := loadQuestConfigFromFS(fsys); err != nil {
		t.Fatal(err)
	}
	if _, ok := QuestByID("jq_newM900"); !ok {
		t.Fatal("分片里的任务应被加载")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run 'TestEmitChainsNodes|TestLoadQuestConfigMergesShards' -count=1`
Expected: FAIL（`undefined: Emit` / 分片未加载）

- [ ] **Step 3: 实现**

`Emit`：按 `ChapterConfigs()` 的顺序把节点分组到章（`一章*` → `main_ch1.json`），组内按（章回顺序, Order）排序后串链；用 `json.MarshalIndent` 产出 2 空格缩进、末尾补 `\n`。
`loadQuestConfigFromFS`：读主文件后 `fs.Glob` 合并分片，`byID` 重建一次。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestEmitChainsNodes|TestLoadQuestConfigMergesShards' -count=1`
Expected: PASS

- [ ] **Step 5: 生成真实分片并落盘**

`cmd/questgen` 补 `-out` 参数（默认 `embed/data/quests`），读 `tasks.json` + `embed/data/npcs.json`，调用 `Emit` 写盘。
Run: `go run ./cmd/questgen -out embed/data/quests`
Expected: 生成 4 个文件；`go run ./cmd/questgen -stats` 仍报 `nodes=324`

- [ ] **Step 6: 全包回归**

Run: `go test ./ -count=1`
Expected: 除 `TestBuildShowQuestPanelWireFormat`、`TestShajieTempExitNPC_NoTeamReloginExit`（P0 前既有失败）外全绿

- [ ] **Step 7: 提交**

```bash
git add questgen/emit.go questgen/emit_internal_test.go quest_shards_internal_test.go quest_config.go embed/data/quests cmd/questgen/main.go
git commit -m "questgen: 生成主线分片并接入服务端加载"
```

---

### Task 5: 任务使者菜单聚合（保证 100% 可接）

**Files:**
- Modify: `npcs.go`（`questEngineNPCMenu` 的调用点，改为「一条 NPC 可挂多条任务」）
- Create: `quest_giver_internal_test.go`

**Interfaces:**
- Consumes: `QuestByID` / `QuestIDs` / `MatchNPC`
- Produces:
  - `func questsOnNPC(st *PlayerState, sceneID int32, npcName string) []*QuestConfig`：返回该 NPC 上「可接」+「可交」的任务（按 `level_req` 升序，最多 5 条）
  - `func questEngineNPCMenuMulti(st *PlayerState, id int32, n NPC, qs []*QuestConfig) NPCMenu`：菜单项 `接受【名】` / `完成【名】` 逐条列出
- 规则：一个任务使者身上可以同时挂多条任务（P1 的 324 节点只有 276 个 NPC，必须聚合）；已在进行中的任务只显示「完成」，未解锁的不显示。

- [ ] **Step 1: 写失败测试**

```go
func TestQuestsOnNPCShowsMultipleAccepts(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "jq_newM901", `{"id":"jq_newM901","name":"[主线]丁","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1001,"x":10,"y":10}],"reward":{"exp":1}}`)
	registerTestQuest(t, "jq_newM902", `{"id":"jq_newM902","name":"[主线]戊","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1001,"x":20,"y":20}],"reward":{"exp":1}}`)
	st := &PlayerState{Level: 20, JIngjie: 3}
	NormalizeQuest(st)

	qs := questsOnNPC(st, 1002, "姬发")
	if len(qs) < 2 {
		t.Fatalf("同一 NPC 应能挂多条可接任务，实得 %d", len(qs))
	}
	m := questEngineNPCMenuMulti(st, 4, NPC{NpcID: 4, Scene: 1002, Name: "姬发"}, qs)
	accepts := 0
	for _, o := range m.Options {
		if strings.HasPrefix(o.Text, "接受【") {
			accepts++
		}
	}
	if accepts < 2 {
		t.Fatalf("菜单应列出多条接受项，实得 %d: %+v", accepts, m.Options)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run TestQuestsOnNPCShowsMultipleAccepts -count=1`
Expected: FAIL（`undefined: questsOnNPC`）

- [ ] **Step 3: 实现**

`questsOnNPC`：遍历 `QuestIDs()`，取当前 step 的 `npc_scene/npc_name` 与该 NPC 匹配的任务；`st.QuestSlot(id) != nil` 且 `questReadyToFinish` → 归「可交」；否则若 `IsQuestUnlocked` 且无槽 → 归「可接」。合并后按 `level_req` 升序，截断 5 条。
`questEngineNPCMenuMulti`：在现有 `questEngineNPCMenu` 基础上循环产出选项；无可用任务时回落到 `说说话/离开`。调用点（`HandleClickNPC` 里原来只取第一条 `q` 的位置）改为取 `qs` 并调用 multi 版本。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestQuestsOnNPC|TestQuestEngineMenu|TestMatchNPC' -count=1`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add npcs.go quest_giver_internal_test.go
git commit -m "quest: 任务使者菜单聚合多条任务"
```

---

### Task 6: 序章与主线的前 14 环对齐

**Files:**
- Modify: `quest_engine.go`（`QuestAutoAcceptAfterNewbie`）
- Modify: `embed/data/quests/main_ch1.json`（生成后由 questgen 补 `hidden_by_prologue` 不适用 → 改为运行时过滤）
- Create: `quest_prologue_internal_test.go`

**Interfaces:**
- Consumes: `info_task_step` 的 17 条功能解锁（读 `embed/info/info_task_step.lua.dec`，已在 P0 之前被 `newbie_quest.go` 用于解锁）
- Produces: `func prologueEquiv(id string) string`：把主线 id 映射到序章 id（`jq_newM001` → `newbie_jqM001` … `jq_newM014`），无映射返回 `""`
- 规则：序章跑完（`NewbieStage=18`）时，若 `jq_newM001–M014` 在配置里存在，则**不**直接跳 `jq_newM015`，而是接 `jq_newM001`；若不存在（P1 未生成这 14 环），保持现有行为跳 `jq_newM015`。

- [ ] **Step 1: 写失败测试**

```go
func TestPrologueEquivMapsFirstFourteen(t *testing.T) {
	if got := prologueEquiv("jq_newM003"); got != "newbie_jqM003" {
		t.Fatalf("映射错误: %q", got)
	}
	if got := prologueEquiv("jq_newM015"); got != "" {
		t.Fatalf("15 环之后无映射，实得 %q", got)
	}
}

func TestAfterNewbieAcceptsM001WhenConfigured(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "jq_newM001", `{"id":"jq_newM001","name":"[主线]初入西岐","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 11, Level: 10, JIngjie: 1, NewbieStage: 18}
	sess.actor = &PlayerActor{UID: 11, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "jq_newM001" {
		t.Fatalf("序章完成应接最前面的主线节点，实得 %q", st.ActiveQuestID)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./ -run 'TestPrologueEquiv|TestAfterNewbieAcceptsM001' -count=1`
Expected: FAIL（`undefined: prologueEquiv`）

- [ ] **Step 3: 实现**

`prologueEquiv`：`jq_newM` + 3 位数字且 ≤ 014 → `newbie_jqM` + 同数字。
`QuestAutoAcceptAfterNewbie`：候选链头从「`prev==""` 的所有任务」改为「按 `Order` 升序的第一个可用链头」，天然选中 `jq_newM001`；找不到才保留旧行为（任一链头）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./ -run 'TestPrologueEquiv|TestAfterNewbie|TestNewbie' -count=1`
Expected: PASS

- [ ] **Step 5: 提交**

```bash
git add quest_engine.go quest_prologue_internal_test.go
git commit -m "quest: 序章衔接改为从最早主线节点开始"
```

---

### Task 7: 全量可通性回归（324 节点）

**Files:**
- Create: `quest_chain_full_internal_test.go`
- Modify: `quest_chain_internal_test.go`（把 P0 的 51 环用例保留为子集断言）

**Interfaces:**
- Consumes: 真实 `embed/data/quests/*.json` + `embed/data/npcs.json`
- 断言四项：
  1. 节点总数 = 324；
  2. 链唯一且连续：链头 1 个、每个 `next` 都存在、遍历完 324 个节点；
  3. 每个节点的 `talk_npc` 目标 NPC 都能在 `npcs.json` 里按（名字,场景）查到；
  4. 串跑：从链头开始逐环 `AcceptQuest` → 把全部 step 标记完成 → `FinishQuest`，`CompletedQuests` 最终等于 324。

- [ ] **Step 1: 写失败测试**

```go
func TestAllMainQuestsPlayable(t *testing.T) {
	if _, err := LoadNPCData(); err != nil {
		t.Fatal(err)
	}
	MustLoadQuestConfig()

	ids := QuestIDs()
	if len(ids) < 324 {
		t.Fatalf("主线节点应 ≥324，实得 %d", len(ids))
	}
	heads := []string{}
	for _, id := range ids {
		if q, _ := QuestByID(id); q.Prev == "" {
			heads = append(heads, id)
		}
	}
	if len(heads) != 1 {
		t.Fatalf("链头应唯一，实得 %d: %v", len(heads), heads)
	}

	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 12, Level: 80, JIngjie: 9}
	sess.actor = &PlayerActor{UID: 12, State: st}
	NormalizeQuest(st)

	cur := heads[0]
	seen := map[string]bool{}
	for cur != "" {
		if seen[cur] {
			t.Fatalf("链条成环: %s", cur)
		}
		seen[cur] = true
		q, ok := QuestByID(cur)
		if !ok {
			t.Fatalf("链上节点不存在: %s", cur)
		}
		if q.LevelReq > 1 {
			st.Level = uint32(q.LevelReq) + 1
		}
		st.JIngjie = uint32(max32(q.JingjieReq, 1))
		srv.AcceptQuest(sess, cur)
		if st.ActiveQuestID != cur {
			t.Fatalf("接取失败: %s (level=%d jingjie=%d)", cur, st.Level, st.JIngjie)
		}
		for i, step := range q.Steps {
			if step.Kind == "talk_npc" {
				if _, found := npcByNameAndScene(step.NPCName, step.NPCScene); !found {
					t.Fatalf("%s step%d 的 NPC 不存在: %q @%d", cur, i, step.NPCName, step.NPCScene)
				}
			}
			st.MarkQuestStepDone(cur, int32(i))
		}
		st.SetQuestStep(cur, int32(len(q.Steps)-1))
		srv.FinishQuest(sess, cur)
		if !st.CompletedQuests[cur] {
			t.Fatalf("交付失败: %s", cur)
		}
		cur = q.Next
	}
	if len(st.CompletedQuests) != len(ids) {
		t.Fatalf("串跑完成数 %d != 节点数 %d", len(st.CompletedQuests), len(ids))
	}
}
```

- [ ] **Step 2: 跑测试，按失败项修生成器**

Run: `go test ./ -run TestAllMainQuestsPlayable -count=1 -v`
Expected: 首次会暴露真实数据问题（NPC 查不到 / 链头不唯一 / 节点数不足）。逐条修 `questgen`（**不改测试断言**），重跑生成器后再测。

- [ ] **Step 3: 跑测试确认通过**

Run: `go test ./ -run TestAllMainQuestsPlayable -count=1`
Expected: PASS（`ok fs2server`）

- [ ] **Step 4: 全包回归**

Run: `go test ./ -count=1`
Expected: 仅剩两条既有失败（同 Task 4 Step 6）

- [ ] **Step 5: 提交**

```bash
git add quest_chain_full_internal_test.go quest_chain_internal_test.go questgen embed/data/quests
git commit -m "quest: 324 节点主线全量可通性回归"
```

---

### Task 8: 文档与重生成守则

**Files:**
- Modify: `docs/superpowers/specs/2026-12-13-quest-system-full-design.md`（补「分片是生成物」的说明）
- Create: `docs/questgen.md`（一页：改文案/改 NPC 后如何重生成、如何加一个手工节点）

**Interfaces:**
- 无代码产出；产出是「下次改内容的人不会手改生成物」的约束。

- [ ] **Step 1: 写文档**

`docs/questgen.md` 必须写清三件事：生成命令、产物范围（`embed/data/quests/*.json` 全部是生成物，手改会被覆盖）、手工节点的正确做法（写进 `embed/data/quest_config.json`，它会与分片合并，重复 id 以分片为准）。

- [ ] **Step 2: 验证文档命令可跑**

Run: `go run ./cmd/questgen -out embed/data/quests; git status --short embed/data/quests`
Expected: 无输出（重生成后无 diff）

- [ ] **Step 3: 提交**

```bash
git add docs/questgen.md docs/superpowers/specs/2026-12-13-quest-system-full-design.md
git commit -m "docs(quest): questgen 重生成守则"
```

---

## 后续计划（不在本计划范围）

P2 日常循环 25 条（`info_routine_task` / `info_timing_task`）、P3 支线/活动/副本，按同格式另写。

---

## 执行记录（2026-12-13）

内联（Native）执行，逐任务 RED→GREEN，全部落地。执行期与计划的偏差：

| 计划口径 | 实际 | 原因 |
| --- | --- | --- |
| 323 个节点 | **324** | 独立用 PowerShell 复核 750 行主线：去重（章回全名 + 任务名）后是 324，原 323 是早期统计漏了一条。 |
| 16 章回 | 16 章回（确认） | `【二章二回】妲己怒伤西岐城` 与 `【二章二回】哪咤闹东海` 是两条不同章回，`NormalizeChapter` 必须保留章回名。 |
| 分片直接覆盖基础配置 | **基础配置里有 2 步以上的节点保留手调** | 覆盖会把 P0 手调的 M027/M028（真实怪物、482 LookNpc 链接、travel 坐标）换成通用模板，`TestQuestOnMoveAdvancesTravelStep` 等直接回归。改为「步骤 ≥2 才保留」，单步 `talk_npc` 空壳节点按文案重新合成。 |
| 未提等价 id 处理 | 分片新增 `equiv` 字段，服务端合并时剔除 | 同一剧情多个客户端 id（`jq_newM018` / `jq_newM020` 都叫「西岐见闻」），不剔会在配置里留下链外的第二份剧情，导致 4 个链头。 |

执行中修掉的 bug：

1. `NormalizeChapter` 只截到 `】`，章回名被砍 → 用 `FindStringIndex` 从 `【` 截到串尾；再补 `stripSpaces` 处理 `【三章三回】 斩候虎侯爷托孤` 的多余空格（否则同章回被算成两条）。
2. 基准 id 选择依赖 map 迭代顺序（Go 随机）→ 生成物不可复现；改为按 id 排序遍历 + `betterBase`（`jq_new` 族优先、M 号最小优先）。
3. 基准行替换时没接管的经验/奖励 → 沿用组内首个非基准行的值（`jq_newM016` 报 100，客户端表是 45）；改为基准行数据全量接管。
4. `travel` 步骤按 0 坐标生成会被 `validateStep` 拒（scene/x/y 必须非 0）→ 只有目标 NPC 有真实坐标时才插 travel。
5. `TestMainQuestChainPlayable` 跑到 324 环时被 `captureSession` 的 512 帧缓冲卡死（写入端阻塞）→ 测试里持续排空；`steps > 300` 的成环阈值改为 `len(QuestIDs())`。
6. `registerTestQuest` 只写 `byID` 不写 `Quests`，`QuestIDs()` 看不到测试任务 → 菜单聚合测试全 0；改为同步追加/替换 `Quests`。

回归结论：

- `go test ./questgen`：全绿（抽取 / 步骤 / 章回 / 分片生成）。
- `go test ./ -run "TestMainline|TestMainQuest|TestQuestsOnNPC|TestPrologue|TestAfterNewbie"`：全绿。
- 整包 `go test ./...`：主包只剩两条**改动前既有**失败（`TestBuildShowQuestPanelWireFormat`、`TestShajieTempExitNPC_NoTeamReloginExit`）；`fs2server/test` 包的 `TestNPCEntityID`/`TestHandshakeLoopback` 等与任务无关（NPC id 生成规则/回环握手），`tmp_boxprobe`、`tmp_legacyattr` 是遗留脚手架目录编译失败，均非本轮引入。

遗留（P2/P3 范围）：任务使者坐标与形象未逐条配置（目前落在章回锚定城的 `常规任务` NPC，兜底西岐告示牌 321）；`fight` 步骤统一用 `shiguan` 形象、`collect` 统一用 `RW01`（客户端表没有「打什么/采什么」的结构化字段，需 P2 按章回手工配置怪物/物品表）。

