# QQ 群消息推送（未变化名单）设计文档

日期：2026-07-18

## 背景与目标

本地 webapp 已能通过"数据推送"把记录同步到部署在 120.48.178.102 的 remote 查询服务（`internal/remote`）。服务器上另有 napcat（OneBot11 HTTP API，`http://127.0.0.1:3000`，带 access token）。

目标：在页面上输入服务器地址和群号，点击"推送到QQ群"后，自动向对应 QQ 群发送**当前最新批次未变化的名单**，附每人当前次数、连续未变批次数，以及日期时间。

参考实现：`qqsg-loudspeaker-monitor/internal/napcat` 的 OneBot11 客户端（已验证本地直连该 napcat 可行）。

## 总体架构（方案 C：推送时顺带同步数据）

点击"推送到QQ群"后，本地 webapp 后端串行两步：

1. **同步数据**：复用现有 `Pusher.PushTo`，把本地最新数据 POST 到 remote `/api/push`；
2. **触发群消息**：调 remote 新接口 `POST /api/notify`（带群号）。remote 从自己刚更新的数据组装消息文本，调本机 napcat `send_group_msg` 发到 QQ 群。

```
浏览器 → 本地 webapp POST /api/notify {url, api_key, group_id}
              │ ① PushTo(url)：同步 PersistedData 到 remote /api/push
              │ ② POST url + /api/notify {group_id}
              ↓
        remote 服务（120.48.178.102）
              │ 读自身 store，组装未变化名单文本
              ↓
        napcat（NAPCAT_URL，默认 http://127.0.0.1:3000）→ QQ 群
```

约束：

- napcat 地址与 token 只存在于 remote 服务端环境变量（`NAPCAT_URL`、`NAPCAT_TOKEN`），前端与本地服务不接触 napcat 凭证。
- 数据同步失败则中止，不发群消息——保证群消息基于最新数据。

## 组件与改动点

| 组件 | 改动 |
|---|---|
| `internal/napcat`（新包） | 从 loudspeaker-monitor 复制 OneBot11 HTTP 客户端，仅保留文本消息段（去掉图片段），保留 3 次线性退避重试 |
| `internal/remote` | 新增 `POST /api/notify`（X-API-Key 鉴权，与 `/api/push` 一致）；store 新增方法返回最新批次未变化名单（姓名、当前次数、连续未变批次数）；消息组装为纯函数 |
| `cmd/server/main.go` | 读取 `NAPCAT_URL` / `NAPCAT_TOKEN` 环境变量并注入 Server |
| `internal/webapp` | 新增 `POST /api/notify` 本地代理接口：入参 `{url, api_key, group_id}`，先 `PushTo` 再转调 remote `/api/notify` |
| 前端 `index.html` | "数据推送"面板内扩展一行：群号输入框 + "推送到QQ群"按钮，复用已有推送地址与 API Key 输入框，群号持久化到 localStorage |

## 接口定义

### remote：`POST /api/notify`

- Header：`X-API-Key`（服务端配置了 API_KEY 时必填，校验逻辑同 `/api/push`）
- Body：`{"group_id": 123456789}`
- 成功：`{"code":0,"msg":"ok","data":{"group_id":123456789,"unchanged":12}}`
- 失败：napcat 未配置 → 500 "服务端未配置 napcat"；napcat 发送失败 → 502 透传错误。

### webapp（本地）：`POST /api/notify`

- Body：`{"url":"http://120.48.178.102:9090","api_key":"...","group_id":123456789}`
- 行为：① `PushTo(url, api_key)`；② POST `url + /api/notify`。任一步失败即返回该步错误。
- 成功透传 remote 的 data。

## 消息格式

```
【集团检查】2026-07-18 21:30
最新批次：202607181
未变化（12 人）：
张三（次数 3，连续 4 批未变）
李四（次数 5，连续 2 批未变）
```

- "未变化"口径与页面红色徽章一致：出现在最新批次、且次数与上一批次相同（`no_change`）；不在最新批次的人不计入。
- 排序：连续未变批次数降序，同数按名字升序。
- 名单为空时正文改为"本批次无未变化人员"。
- 时间为服务器的北京时间（`Asia/Shanghai`），格式 `2006-01-02 15:04`。
- 消息正文超过 4000 字符时截断名单，并追加"……等共 N 人"。

## 错误处理

- 数据同步失败 → 本地接口直接返回错误，不发群消息。
- napcat 调用失败（客户端内置重试 3 次后仍失败）→ remote 返回 502，webapp 透传错误文案到前端 `pushStatus`。
- 群号必须为正整数，前后端都校验。
- remote 未配置 `NAPCAT_URL` → 明确报错"服务端未配置 napcat"。

## 测试

- remote store：最新批次未变化名单口径单测（含"不在最新批次的人不计入"）。
- remote notify handler：`httptest` 假 napcat 服务，断言请求路径 `/send_group_msg`、`group_id` 与消息文本。
- 消息组装纯函数单测：空名单、排序、超长截断。
- webapp 代理 handler：假 remote 服务，验证先 push 后 notify 的顺序及失败中止。

## 部署

服务器 120.48.178.102 重新编译部署 `cmd/server`，设置：

```
NAPCAT_URL=http://127.0.0.1:3000
NAPCAT_TOKEN=<napcat access token>
```

README 补充说明；token 不进仓库。
