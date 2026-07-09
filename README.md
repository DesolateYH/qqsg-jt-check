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

