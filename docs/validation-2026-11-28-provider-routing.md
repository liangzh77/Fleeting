# 验证记录：按北京时间分时段切换模型服务商（2026-11-28）

## 0. 背景与要求

用户要求**删掉原来的单一模型配置**（火山方舟 Ark / `deepseek-v4-1-flash-260910`），改为两个服务商按北京时间分时段使用：

- **北京时间 20:00–次日 02:00**：DeepSeek 官方（`https://api.deepseek.com`，模型 `deepseek-flash`）
- **其余时段**：Ollama Cloud（`https://ollama.com/v1`，模型 `deepseek-v4.1-flash`）

## 1. 发现：线上已经不是 Node 版

仓库在 11-02 已迁移为 **Go 单二进制**（`cmd/fleeting` + `internal/*`，提交 `ca727d9`，后续 `1bbb5f9`、`98aa032`），
Node 版代码与 `deploy/deploy.sh` 已从 main 删除；线上 `fleeting.service` 的 `ExecStart` 是
`/srv/apps/fleeting/current/fleeting`（Go 二进制，`Docs=https://liangz77.cn/private`）。

**事故与恢复**：我先按本地旧工作区（落后 4 个提交）跑了 Node 版的 `deploy/deploy.sh`，它把 `current`
切成了 Node release 目录，systemd 找不到 `current/fleeting` 二进制 → `status=203/EXEC`，服务进入自动重启循环
（约 0:08:48–0:08:59，11 秒）。立即把 `current` 指回 `releases/20261102-160433` 并重启，服务恢复 `active`、本机 3010 = 200。
教训：**部署前先 `git fetch` 确认线上实现与部署脚本**，不要凭上次会话的记忆直接发布。

随后 `git stash` 了 Node 版未提交改动，`git merge --ff-only origin/main` 升到 Go 版，在 Go 版重新实现。

## 2. 两个新服务商的实测（真实请求，不含私人文本）

| 服务商 | `/models` | 应用请求体（`response_format` + `max_tokens:8192`） | 默认思考 | `reasoning_effort:"none"` |
| --- | --- | --- | --- | --- |
| DeepSeek 官方 | 200，含 `deepseek-flash` | 200 | 开（70 reasoning tokens，返回 `reasoning_content`） | 关闭（5 tokens，无 `reasoning_content`） |
| Ollama Cloud | 200，含 `deepseek-v4.1-flash` | 200 | 开（completion 64 tokens 但正文很短） | 关闭（10 tokens） |

结论：两家都兼容应用现有的请求体，且**都默认开思考**，因此两处都显式配置 `reasoningEffort: "none"`。

## 3. 实现（Go 版）

| 位置 | 内容 |
| --- | --- |
| `internal/config/config.go` | `LLM` 增加 `Timezone`、`Routes []Route`；`Route{From,To,Provider LLM}`；`ParseClock`、`ParseRoutes`（最多 8 条、`HH:MM`、`from != to`、provider 三字段非空、可选 `reasoningEffort`/`extraBody`/`timezone`，错误信息不含密钥） |
| 同上 | `Config.ProviderAt(now)`：按 `llm.timezone`（缺省应用时区）取当地分钟数；窗口**左闭右开**、可跨零点；**先匹配先生效**；无命中回落到顶层 `llm` |
| 同上 | 顶层 `llm.baseUrl/apiKey/model/...` 保留为**兜底提供商**，未配置 `routes` 时行为与旧版完全一致 |
| `internal/ai/ai.go` | `AI.now`（默认 `time.Now`）+ `Provider()`；`Configured()` 按当前时段判断；`generator.call` 每次调用前重新选择提供商（URL、`Authorization`、`model`、`reasoning_effort`、`extraBody` 一起换），并记录本次实际用到的模型 |
| `internal/store/store.go` | `SaveReady(id, data, generatedAt, model)` 一并写入实际使用的模型（跨时段时用 ` + ` 连接） |

配置形状（`config.example.json` 与两份私有用例同构）：

```json
"llm": {
  "baseUrl": "https://ollama.com/v1",
  "apiKey": "…",
  "model": "deepseek-v4.1-flash",
  "reasoningEffort": "none",
  "timezone": "Asia/Shanghai",
  "routes": [
    { "from": "20:00", "to": "02:00",
      "provider": { "baseUrl": "https://api.deepseek.com", "apiKey": "…",
                    "model": "deepseek-flash", "reasoningEffort": "none" } }
  ]
}
```

## 4. 测试

`go test ./...` 全绿（原有测试 + 新增）：

- `internal/config`：`20:00` 含 / `02:00` 不含、跨零点、`19:59`、`12:00`；路由时区（UTC vs 北京）与空时区回退；不跨零点窗口与重叠窗口「先写的生效」；无 `routes` 时与旧行为一致；非法配置（非数组、>8 条、`8:00`、`from==to`、缺 provider、空密钥、空模型、非法时区、`extraBody` 覆盖 `model`）全部拒绝，且错误信息**不含密钥**。
- `internal/ai`：注入时钟，20:30 的请求全部打到 DeepSeek（host/鉴权头/model/reasoning_effort 全部核对），03:00 的请求全部打到 Ollama；结果行的 `model` 记录实际提供商；只有路由完整时 `Configured()` 才在窗口内为真。

## 5. 真实链路验证（本地，真实配置，库副本）

| 场景 | 提供商 | 结果 | 耗时 | 分段 | 来源覆盖 |
| --- | --- | --- | --- | --- | --- |
| 仅路由（强制 DeepSeek） | `deepseek-flash` @ api.deepseek.com | `ready` | 2.8s | 5 | 2/2 |
| 仅默认（强制 Ollama） | `deepseek-v4.1-flash` @ ollama.com | `ready` | 3.2s | 5 | 2/2 |

生成前后各做一次 `data/backups/` 一致性备份；验证用库副本，真实库只在最后确认状态。

## 6. 部署

- 远端配置先备份：`shared/backups/config.local.json.bak-before-provider-switch-20261128000837`（0600）。
- `llm` 段整体替换为新的两提供商配置，`origin/database/passwordHash` 未动；Ark 字段已完全消失（`volces` 不再出现）。
- 按 `deploy/deploy.ps1` 的等价流程手动发布（macOS 无 pwsh）：
  交叉编译 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0`（`-trimpath -ldflags "-s -w"`）→ 打包 `fleeting + web/ + deploy/ + config.example.json + README.md`
  → 上传 → 远端执行 `deploy.ps1` 中同一段脚本（切换前用新二进制做一致性备份、装 unit/cron、切换 `current`、重启、探活、保留 5 个 release、失败自动回滚）。
- 结果：release `20261128-provider-routing`，`previous` = `20261102-160433`，`fleeting` **active**，本机 `3010` = 200，
  切换前备份 `fleeting-2026-11-27T16-11-05.sqlite`。启动即通过配置校验（`routes` 非法会拒绝启动），
  二进制内含 `llm.routes` 校验文案，`fleeting backup` 能读同一份配置完成备份。
- 公网：`/fleeting/` 200、`/fleeting/app.js` 200、`/fleeting/api/session` 401；主站 `/`、`/private` 200 未受影响。

## 7. 回退

1. 代码：`ln -sfn /srv/apps/fleeting/releases/20261102-160433 /srv/apps/fleeting/current && systemctl restart fleeting`
2. 配置：`cp /srv/apps/fleeting/shared/backups/config.local.json.bak-before-provider-switch-20261128000837 /srv/apps/fleeting/shared/config.local.json && chown fleeting:fleeting … && chmod 600 … && systemctl restart fleeting`
3. 数据未改动（新代码只改 `results.model` 的写入值，schema 未变）。

## 8. 已知边界

- 时段只看服务端时钟与配置时区；服务器时区/时钟漂移会影响选择（可 `timedatectl` 核对）。
- 自动整理固定在 01:00，落在 20:00–02:00 窗口内，所以会走 DeepSeek；这一点已在 README 注明。
- 一次跨边界的任务可能用到两个模型，结果里记为 `A + B`；历史结果不追改。
- Ollama Cloud 返回体不含 `reasoning_content`，但其 `completion_tokens` 明显包含思考，故同样显式关闭。
- 未做的：没有对两家的生成质量做 A/B 对比（只验证链路、结构校验与证据落地）。
