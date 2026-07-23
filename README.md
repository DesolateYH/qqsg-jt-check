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

接口：`POST /api/notify`，Body `{"group_id": 123456789}`，鉴权同 `/api/push`（`X-API-Key`）。

本地页面用法：在"数据推送"面板填写推送地址、API Key 和 QQ 群号，点击"推送到QQ群"。本地会先同步数据到远程服务端，再由服务端组装消息并经 napcat 发送，保证群消息基于最新数据。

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

