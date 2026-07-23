# 请假系统设计文档

日期：2026-07-24

## 背景与目标

现有系统：本地 webapp 采集 OCR 记录 → 存 `data/records.json` → 点"推送到QQ群"时，先把全量 `PersistedData`（records/aliases/merge_audits）push 到远程 `/api/push`，再调远程 `/api/notify`。远程侧 `UnchangedPeople()` 找出"最新批次次数与上一批次相同"的人（没做福利），`buildNotifyMessage` 生成群通报：`名字（当前次数 X，连续 N 天未做福利，本月第 M 次）`，并生成 `/C20` 军团频道公开点名名单，经 napcat 发到 QQ 群。

目标：针对某个角色可录入"请假 x 天"。请假期间：

1. 通报里该人的行尾带上"请假剩余 x 天"；
2. 请假期间的"没做福利"**不计入**"连续 N 天未做"和"本月第 M 次"两个累计；
3. **仍会通报**（不会因为不计入就从名单里消失）；
4. 不出现在 `/C20` 公开点名名单里。

## 关键决策（已与用户确认）

| 决策点 | 结论 |
|---|---|
| "x 天"单位 | **按自然日**（北京时区）。同一天多次推送不重复扣减 |
| 出现时机 | **只在没做福利（未变化）时**列入名单，带请假后缀，且不计入累计；做了福利照常不出现 |
| 豁免范围 | **两个计数都冻结**：连续 N 天未做 + 本月第 M 次 |
| /C20 点名 | 请假的人**不点名** |
| 录入方式 | **网页 UI 管理区**，随 `PersistedData` 推送同步到远程 |

## 数据模型

请假数据以本地 webapp 为单一事实源，随 `PersistedData` 推送到远程（与 `aliases`/`merge_audits` 同一链路）。

新增 `model.Leave`，并加入 `model.PersistedData.Leaves []Leave`：

```go
type Leave struct {
    Name      string    `json:"name"`        // 角色名，对齐 Record.Name 的规范名
    Start     string    `json:"start"`       // "2006-01-02"，含当天，北京时区
    End       string    `json:"end"`         // "2006-01-02"，不含当天（排他）
    CreatedAt time.Time `json:"created_at"`
}
```

用**起止日期**（而非"天数"）存储的理由：

- 录入时用户填天数 → `Start = 今天`、`End = 今天 + 天数`；
- "提前取消"只需把 `End` 截到今天，语义清晰；
- 历史请假窗口天然保留，可正确地对过去批次做"冻结"回算。

窗口语义（北京时区）：

- **在请假**判定：某条 record 的北京日期 `d` 满足 `Start ≤ d < End`。
- **剩余天数**（含今天）：`End − today`（整天数）。请假 3 天当天 = 3，末日 = 1，`End` 当天 = 0（已失效）。
- 一个人可有多个历史窗口；**当前活跃**窗口最多一个。再次请假会把旧的活跃窗口截断（`End = 今天`）后再加新窗口。**过期窗口不删除**——否则无法正确地对过去批次做冻结回算。

`model.PersistedData` 由 `{Records, Aliases, MergeAudits}` 扩展为增加 `Leaves []Leave`（`json:"leaves,omitempty"`）。旧数据文件无该字段时解析为 nil，兼容。

## 组件与改动点

| 组件 | 改动 |
|---|---|
| `internal/model` | 新增 `Leave` 类型；`PersistedData` 增加 `Leaves`；新增窗口数学纯函数（`OnLeave`/`RemainingDays`/活跃窗口筛选），北京时区 |
| `internal/webapp/store` | 内存持有 `leaves`；`Load`/`ExportPersistedData` 纳入 `Leaves`；新增 `AddLeave(name, days)` / `ListActiveLeaves()` / `CancelLeave(name)`，均触发落盘保存 |
| `internal/webapp` handlers | 新增 `POST /api/leaves`、`GET /api/leaves`、`DELETE /api/leaves` |
| 前端 `index.html` | "数据推送"附近新增"请假管理"区块：录入（角色名 + 天数）、活跃请假列表（剩余天数 + 起止 + 取消按钮）；提示"需下次推送才影响通报" |
| `internal/remote/store` | 内存持有 `leaves`；`Load`/`ReplaceAll` 纳入 `Leaves`；`UnchangedPeople()` 消费请假窗口做冻结与剩余天数 |
| `internal/remote/notify` | `buildNotifyMessage` 行尾附"请假剩余 y 天"；`buildChannelNotice` 排除在请假的人；冻结版 streak / month 计数 |

## 通报行为（远程侧）

远程 `Store` 增加 `leaves []model.Leave`，`ReplaceAll`/`Load` 一并接收。通报计算消费它：

- **进入名单判定不变**：仍是"最新批次次数 == 上一批次次数"（`no_change`）才进未变化名单。请假不改变这一步；做了福利照常不出现。
- **两个计数都冻结**：计算"连续 N 天未做"和"本月第 M 次"时，**跳过"较新一条 record 落在该人任一请假窗口内"的相邻比较**——该比较既不 +1，也不中断连续（透明处理）。因此显示的是请假前累计的冻结值。
  - 例：某人已连续 3 次漏做（streak 3），随后请假期间又漏做 → 请假那次被跳过，显示仍为 3。
- **行尾带请假剩余**：命中活跃请假（最新批次日期在窗口内）时：
  - 冻结后连续 ≥ 1：`名字（当前次数 X，连续 N 天未做福利，本月第 M 次，请假剩余 y 天）`
  - 冻结后连续 = 0（此前无非请假漏做）：`名字（当前次数 X，请假中，剩余 y 天）`，避免出现"连续 0 天"的怪异文案。
- **/C20 不点名**：`buildChannelNotice` 过滤掉当前在请假的人，不进"公布一下今天没做福利的名单"。

"较新一条 record 落在窗口内"的日期取 `record.CreatedAt` 转北京时区后的日历日。

## 接口定义（webapp 本地）

### `POST /api/leaves`

- Body：`{"name":"张三","days":3}`
- 行为：`Start = 今天(北京)`，`End = 今天 + days`；若该人已有活跃窗口，先截断旧窗口（`End=今天`）再加新窗口。落盘保存。
- 校验：`days` 必须为正整数（≤ 0 → 400）；`name` 非空。`name` 不在现有记录中时允许提交，但返回提示信息（`data.warning`）。
- 成功：`{"code":0,"msg":"ok","data":{"name":"张三","start":"2026-07-24","end":"2026-07-27","remaining":3}}`

### `GET /api/leaves`

- 返回当前活跃请假列表（今天在 `[Start, End)` 内），每项含 `name/start/end/remaining`，按剩余天数或名字排序。

### `DELETE /api/leaves`

- Body：`{"name":"张三"}`
- 行为：把该人活跃窗口 `End` 截到今天（今天起不再算请假；今天之前的请假日仍豁免）。若无活跃窗口 → 404/幂等成功（返回未找到提示）。落盘保存。

三个写操作只改本地数据；**实际影响通报要等下一次"推送到QQ群"**把数据同步到远程，UI 上明确提示。

## 前端

"数据推送"面板附近新增"请假管理"区块：

- **录入**：角色名输入（可复用现有记录名，输入即可）+ 天数输入 + "请假"按钮。开始日期默认北京时间今天（不做补录；数据模型仍支持任意 Start，为将来留口）。
- **列表**：显示当前在请假的人——名字、剩余天数、起止日期，每行一个"取消"按钮。
- 操作后刷新列表，并提示"请假已保存，将在下次推送到QQ群后生效"。
- 人员表可加一个轻量"请假中"标记（可选，不阻塞主流程）。

## 错误处理

- `days ≤ 0` 或非整数 → 400。
- 取消不存在的活跃请假 → 返回未找到提示（幂等，不报错）。
- `name` 不在现有记录中 → 允许提交并提示（可能是名字尚未采集或有别名差异）。
- 请假数据解析失败不影响 records 主流程（`Leaves` 缺失按空处理）。

## 测试

- **窗口数学**（`internal/model`）：剩余天数、`OnLeave` 边界（Start 当天 / End 前一天在内、End 当天失效）、跨月、取消截断，全部用北京时区固定日期用例。
- **冻结逻辑**（remote）：请假批次被跳过、不中断连续；请假前有 streak → 冻结保值；首次漏做即在请假 → streak/month = 0 走简化文案。
- **通报渲染**（remote 纯函数）：行尾后缀两种文案、`/C20` 排除在请假的人、超长截断仍成立、名单为空。
- **同步**：`PersistedData` 含 `Leaves` 的序列化往返；push → remote `ReplaceAll` 落库；旧数据无 `leaves` 字段兼容。
- **webapp store/handlers**：`AddLeave` 替换活跃窗口、`ListActiveLeaves` 只返回活跃、`CancelLeave` 截断；三个 API handler 参数校验与响应。

## 范围

单一内聚特性（model + webapp store/API/UI + remote store/notify），一个实现计划即可，无需拆分。
