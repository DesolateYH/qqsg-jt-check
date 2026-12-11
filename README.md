# 截图 OCR 识别系统（Go + 前端嵌入）

## 1. 功能概览
- 前端可视化页面：截图触发、OCR识别、记录列表、筛选排序、行内编辑、批量操作
- 后端 REST API（Gin）：截图、OCR、记录管理
- 存储：本地 JSON 文件，读写锁保护并发一致性
- 静态资源：通过 go:embed 嵌入到单一二进制

## 2. 依赖安装
- Go 1.21+
- Tesseract OCR（命令行可用）
- 中文英文语言包：`chi_sim`、`eng`
- 可选（E2E）：Node.js 18+、Playwright

## 3. 启动方式
```bash
go run .
```

默认监听 `:8080`，启动后自动打开浏览器访问首页。

可选环境变量：
- `PORT`：服务端口，默认 `8080`
- `OCR_LANG`：OCR语言，默认 `chi_sim+eng`

腾讯云 OCR：在页面"截图与识别"面板点击"配置凭证"填写 SecretId/SecretKey（腾讯云控制台 → 访问管理 → API 密钥管理），保存即生效；凭证与引擎选择保存在本地 `data/settings.json`（已 gitignore，含敏感信息请勿外传）。

### QQ 群消息推送

远程服务端（`cmd/server`）支持把"最新批次未变化名单"推送到 QQ 群，依赖同机部署的 napcat（OneBot11 HTTP）：

| 环境变量 | 说明 | 示例 |
| --- | --- | --- |
| `NAPCAT_URL` | napcat 的 OneBot11 HTTP 地址，不设置则禁用群推送 | `http://127.0.0.1:3000` |
| `NAPCAT_TOKEN` | napcat access token，无则留空 | |

远程服务端接口：`POST /api/notify`，Body `{"group_id": 333833515, "skip_channel_notice": false}`，鉴权同 `/api/push`（`X-API-Key`）。`skip_channel_notice` 为 `true` 时消息保留未变化名单和次数不足段，但去掉末尾「【军团频道通知】」的 `/C20` 频道点名。

本地页面用法：推送地址和两个 QQ 群号已写死在代码中——地址见 `internal/webapp/pusher.go` 的 `defaultRemoteURL`（`http://example.com:1234`）；群号见 `internal/webapp/notify.go`：群 1 为 `defaultNotifyGroupID`（`333833515`，完整消息），群 2 为 `secondNotifyGroupID`（`957922968`，去掉频道通知段）。页面只读展示这两个群号，各配一个推送按钮，点哪个群就只发哪个群；本地 `/api/notify` 只接受这两个群号，拒绝其他值。推送时本地会先同步一次数据到远程服务端，再由服务端组装消息并经 napcat 发送，保证群消息基于最新数据。

#### 次数不足名单

群消息在"未变化名单"之后还会附一段"次数不足"——做了福利但比大多数人少的人：

- **今日次数**：`ocr_text` 是累计值，所以今日次数 = 本批次 − 该人上一条记录。
- **基准次数**：当天所有"有做"的人里出现最多的次数（众数）。众数人数不到"有做"人数的一半时视为当天没有可信基准，整段不输出；众数打平取较小值，避免把做得多的那一半当成标准去点名少的一半。基准是动态的，不写死 3。
- **上榜条件**：`0 < 今日次数 < 基准`。次数没变的人归"未变化"段，不重复出现。
- **一天一比**：只统计"上一条记录正好是前一天"的人。漏推一天（如 08-25 → 08-27）会让次数变成两天累积、基准虚高并冤枉正常人，所以这种批次整段不输出；同一天的第二个批次同理跳过。花名册偶尔静默丢行，因此这个判断是按人而非按批次做的，个别人数据旧只跳过这个人，不影响其他人的基准。
- **请假**：照样出现在这一段，行尾附"请假剩余 y 天"。这一段不进 `/C20` 军团频道点名（频道行只点"没做福利"的人）。

### 请假

在"请假管理"面板给某个角色登记"请假 x 天"（从当天北京时间起算，覆盖 x 个自然日）。请假期间：

- 该人若没做福利，通报里其行尾带"请假剩余 y 天"；
- 请假期间的"没做"不计入"连续 N 天未做"和"本月第 M 次"两个累计（冻结/跳过）；
- 不会出现在 `/C20` 军团频道的公开点名名单里；
- 仍会出现在群消息未变化名单里（不会被静默隐藏）。

请假数据随"推送数据/推送到QQ群"同步到远程后生效；"取消"会把该人请假窗口截止到今天（之前的请假日仍豁免）。接口：`POST/GET/DELETE /api/leaves`。

## 4. API 列表
- `POST /api/screenshot`：执行截图，返回 `image/png` 二进制
- `POST /api/ocr`：截图 + OCR + 落库
- `GET /api/ocr/engine`：查询当前识别引擎与腾讯云可用性
- `PUT /api/ocr/engine`：切换识别引擎，body `{"engine":"paddle"|"tencent"}`（即时生效并持久化）
- `GET /api/ocr/config`：查询识别引擎与腾讯云凭证状态（SecretId 掩码，绝不回传 SecretKey）
- `PUT /api/ocr/config`：保存/清除腾讯云凭证，body `{"secret_id","secret_key","region"}`，保存即热生效
- `GET /api/records`：分页列表（默认每页20）
- `GET /api/records/timeline?name=xxx&fuzzy=true|false`：按 name 返回时间序列与 count 变化
- `PUT /api/records/:id`：行内编辑 name/count
- `DELETE /api/records/batch`：批量删除
- `POST /api/records/batch/reset`：批量重置 count=0
- `POST /api/records/batch/export`：批量导出CSV（返回CSV文本）

统一 JSON 返回结构（除截图二进制接口）：
```json
{"code":0,"msg":"ok","data":{}}
```

## 5. 数据文件与备份策略
- 记录文件：`data/records.json`
- 截图目录：`data/screenshots/`
- 写入策略：先写临时文件再原子重命名，降低中断导致的数据损坏风险
- 建议备份：按天复制 `data/records.json` 至 `backup/records_YYYYMMDD.json`

## 6. 测试
- 单元测试：
```bash
go test ./...
go test -cover ./internal/webapp
```

- 集成测试（Playwright）：
```bash
npm install
npx playwright install
npm run e2e
```

## 7. 性能说明
- 过滤与排序基于内存数据进行，JSON 文件仅用于持久化
- 大数据量建议定时归档旧记录，保持常驻内存数据可控

