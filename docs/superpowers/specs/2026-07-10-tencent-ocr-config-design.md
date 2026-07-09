# 设计：页面内配置腾讯云 OCR 凭证

日期：2026-07-10
分支：`tencent-ocr-config`（worktree 内实施，基于 master `cfed529`）
前置：`2026-07-10-tencent-ocr-design.md`（腾讯云 OCR 引擎，已合并）

## 1. 背景与目标

腾讯云凭证目前只能通过环境变量（`TENCENT_SECRET_ID` 等）在启动前配置，对双击 exe 使用的单机场景不友好。

目标：**凭证与引擎选择全部改为页面内配置**，持久化到本地文件，保存即生效（热更新，无需重启）；同时**移除**腾讯相关环境变量逻辑（`TENCENT_SECRET_ID` / `TENCENT_SECRET_KEY` / `TENCENT_OCR_REGION` / `OCR_ENGINE`），配置入口归一。`OCR_LANG` 与本功能无关，保留。

不做的事：

- 不加密存储凭证（本地单机工具，文件权限 0600 + gitignore 足够）
- 不做多套凭证管理
- 不回传完整凭证到前端

## 2. 设置存储（`internal/webapp/settings.go`）

新增 `SettingsStore`，管理 `data/settings.json`：

```go
type Settings struct {
	Engine           string `json:"engine,omitempty"`
	TencentSecretID  string `json:"tencent_secret_id,omitempty"`
	TencentSecretKey string `json:"tencent_secret_key,omitempty"`
	TencentRegion    string `json:"tencent_region,omitempty"`
}

func NewSettingsStore(path string) *SettingsStore
func (s *SettingsStore) Load() (Settings, error)   // 文件不存在 → 返回零值，不报错
func (s *SettingsStore) Save(Settings) error        // 临时文件 + 原子重命名，权限 0600
```

- 互斥锁保护并发读写
- `data/settings.json` 加入 `.gitignore`（含凭证，绝不入库）

## 3. `OCRService` 热更新

- `NewOCRService` **移除**全部腾讯环境变量读取，回到只接收 `lang`
- 现有 `engineMu` 改名 `mu`，同时保护 `engine` 与 `tencent` 两个字段
- 新增方法：

```go
// ConfigureTencent 热更新腾讯客户端。
// 非空凭证 → 新建客户端替换；两者皆空 → 清除客户端，
// 且当前引擎为 tencent 时自动切回 paddle（返回是否发生了引擎回退）。
func (s *OCRService) ConfigureTencent(secretID, secretKey, region string) (engineReset bool, err error)
```

- 凭证展示数据（掩码 id、region）由 GET 接口直接从 `SettingsStore` 读取，`OCRService` 不冗余保存凭证值（单一事实来源）

**启动流程**（`server.go` 的 `Run`）：`NewSettingsStore` → `Load` → 有凭证则 `ConfigureTencent` → `settings.Engine` 合法则 `SetEngine`（失败仅 `AddUILog`，回落 paddle）。`App` 持有 `settings *SettingsStore`。

## 4. API

沿用统一返回结构。凭证接口：

**`GET /api/ocr/config`** →

```json
{"engine":"paddle","tencentAvailable":true,"configured":true,"secretIdMasked":"AKID****abcd","region":"ap-guangzhou"}
```

- `secretIdMasked`：前 4 位 + `****` + 后 4 位；长度 ≤ 8 时全掩码（`********`）
- **任何接口都不回传 SecretKey 和完整 SecretId**

**`PUT /api/ocr/config`**，body `{"secret_id":"...","secret_key":"...","region":"..."}`：

| 输入 | 行为 |
|---|---|
| id 与 key 都非空 | 全量更新凭证 |
| id 非空、key 为空、已配置过 | 保留原 key，更新 id/region |
| id 非空、key 为空、未配置过 | 报错（首次配置必须提供 key） |
| id 为空、key 非空 | 报错（SecretId 必填） |
| id 与 key 都为空 | 清除凭证；引擎在 tencent 时自动回 paddle |
| region 为空 | 默认 `ap-guangzhou` |

处理顺序：校验 → `ConfigureTencent` 热更新 → `SettingsStore.Save`（含引擎回退后的 engine 值）→ 返回 GET 同构响应。

**`PUT /api/ocr/engine`**（现有）：切换成功后把 engine 持久化到 settings.json（`SettingsStore.Save`）。

## 5. 前端（`index.html`）

- 引擎下拉框旁新增"配置凭证"按钮（`btn-ghost btn-sm`）
- 点击弹出配置对话框（沿用现有 `editModal` 的 modal 结构与样式）：
  - SecretId：文本框；已配置时占位符显示掩码值
  - SecretKey：`type="password"`；已配置时占位符提示"留空保持不变"
  - Region：文本框，占位符 `ap-guangzhou`
- 保存 → `PUT /api/ocr/config` → 成功后刷新引擎下拉框（腾讯选项解禁/置灰、提示语更新），`setStatus` 反馈
- 清除凭证：SecretId 与 SecretKey 都清空后保存
- 页面加载时 `GET /api/ocr/config` 替代原 `GET /api/ocr/engine` 初始化（engine 接口保留，兼容切换调用）

## 6. 错误处理

- `ConfigureTencent` 客户端创建失败 → PUT 返回 400 与具体原因，不落盘
- settings.json 损坏（JSON 解析失败）→ 启动时 `AddUILog` 警告并按零值继续（不崩溃）
- `Save` 失败 → PUT 返回 500，热更新已生效的客户端不回滚（下次保存修复）

## 7. 测试

全部离线：

1. `SettingsStore`：读写往返、文件缺失返回零值、损坏 JSON 报错、保存后文件权限 0600（Windows 上跳过权限断言）
2. `OCRService.ConfigureTencent`：配置后 `TencentAvailable()==true`；清空后客户端移除且引擎 tencent→paddle（`engineReset==true`）
3. API：GET 掩码正确且响应不含 key/完整 id；PUT 首次配置、留空 key 保留原值、首次配置缺 key 报错、清除凭证、engine 联动回退；`PUT /api/ocr/engine` 后 settings.json 中 engine 已更新
4. 删除上一轮的 `TestNewOCRServiceEngineFromEnv`（环境变量逻辑移除）
5. 前端手工验收（Windows 环境，真实凭证）

## 8. 文档与实施

- README：环境变量段删除 TENCENT_* / OCR_ENGINE，改为"页面内配置凭证"说明 + settings.json 含敏感信息的提示；API 列表补充 `GET/PUT /api/ocr/config`
- 实施于 worktree 分支 `tencent-ocr-config`，完成并通过 `go test ./internal/...` 后合并回 master 并推送
