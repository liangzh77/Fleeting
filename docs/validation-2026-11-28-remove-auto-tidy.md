# 验证记录：删除每日 01:00 自动整理（2026-11-28）

## 0. 要求

用户要求「把自动整理删掉」：应用**不再有任何定时或后台的模型请求**。整理只在登录用户点击
「AI 整理 / 重新生成」并确认隐私提示时发生。

## 1. 删除内容

| 位置 | 改动 |
| --- | --- |
| `internal/scheduler/` | 整个包删除（`Tick`/`Start`/`Stop`、`yesterday`、每分钟 ticker 与启动补检），连同其测试 |
| `cmd/fleeting/main.go` | 去掉 `scheduler` import、`New/Start/Stop` 调用；服务只做 HTTP |
| `internal/ai/ai.go` | `Generate(kind, period, automaticDay)` → `Generate(kind, period)`；超过 12 万字符/500 条现在**一律**在发请求前拒绝；去掉自动尝试的专用错误 |
| `internal/store/store.go` | 删除 `ErrAutoAttempted`，`ClaimResult` 不再写 `auto-day:<date>` 标记 |
| `internal/server/server.go` | 两参调用 |
| `web/app.js` | 提示改为「尚未生成；只有你点击并确认时才会发送原文，不会自动发送。」 |
| `README.md`、`deploy/README.md` | 删除 01:00 自动整理与「自动尝试每天最多一次」的描述；隐私段改为「没有任何定时或后台任务」 |

保留（与自动整理无关）：截断时的自动拆分/重试、AI 结构修复重试、部署脚本的健康检查自动回滚。

## 2. 代码层验证

- `go build ./...`、`go vet ./...`、`gofmt -l` 干净；`go test ./...` 全绿（删除 scheduler 的测试，其余不变）。
- `grep -rn "NewTicker|time.AfterFunc|cron" --include=*.go internal/ cmd/` 只剩 `main.go` 的注释说明 cron 由部署脚本使用，
  代码里**没有任何定时器**。
- 本地起服务（`/tmp/fleeting-local`）：`/` 200、`/api/session` 401；进程内无调度器。

## 3. 线上清理与发布

- 发布 release `20261128-no-auto-tidy`（交叉编译 → 打包 → 上传 → 执行 `deploy.ps1` 的同一段远端脚本：
  切换前一致性备份、装 unit/cron、切 `current`、重启、探活、保留 5 个 release、失败自动回滚）。
- 数据库里遗留的 `auto-day:*` 标记已无用：先做一致性备份，再 `DELETE FROM meta WHERE key LIKE 'auto-day:%'`，
  仅删除这些标记（不含原文、不含 `password`/`timezone`）。

## 4. 结果与边界

- 现在**唯一的**模型请求来源是已登录用户在页面上的显式操作（`POST /api/generate`）。
- 未完成的任务在重启时仍标记为失败（原有行为），旧结果保留。
- 手动整理仍受 12 万字符 / 500 条限制；此前只有自动任务能绕过该限制，现在没有绕过路径。
- 历史文档 `docs/validation-2026-10-07-ai-truncation-parallel-schedule.md`、`docs/migration-go-2026-11-02.md`
  记录的是当时的实现，保留作为历史；以本文为准。
