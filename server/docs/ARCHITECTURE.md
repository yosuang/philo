# Philo Server 系统与工程架构手册 (ARCHITECTURE.md)

本文档定义 `server/` 模块的运行时拓扑、四层 Go 包依赖模型与 `depguard` 护栏、双引擎持久化（`goose` + `sqlc`）、OpenAPI + Echo v5 契约闭环及验证门禁。

### 权威事实源索引

| 契约 / 清单 | 唯一事实源 |
| :--- | :--- |
| HTTP OpenAPI 契约与 Wire DTO / Echo v5 路由生成 | `server/api/openapi.yaml` → `server/pkg/protocol/types.gen.go`、`server/internal/server/api.gen.go` |
| 数据库表结构与双引擎 SQL 查询 | `server/migrations/{postgres,sqlite}/`、`server/internal/store/queries/{postgres,sqlite}/`、`server/sqlc.yaml` |
| 服务端引导环境变量 | `server/.env.example`、`server/internal/config/bootstrap.go` |
| Go 工具链与任务编排 | `server/go.mod`、`.mise.toml` |
| 包边界与代码质量护栏 | `server/.golangci.yml`（`depguard` + `sloglint`） |

---

## 1. 运行时拓扑与组合根

- **`server/cmd/philo-server`（纯组合根）**：`main()` 仅调用 `os.Exit(runServer())`，依次加载 `config.FromEnv()`、初始化 `telemetry.NewLogger`、解析 Bearer 凭据与 `vault.ResolveKey`、通过 `store.OpenWithRetry` 打开并自动迁移数据库、自底向上一次性装配 Layer 1 → Layer 2 → Layer 3 协作者，并经由 `echo.StartConfig` 运行 HTTP/WS 服务。
- **LIFO 优雅停机顺序**：`Echo HTTP 停服 → runtime.Runtime 后台排空 (rt.Wait()) → events.Hub WebSocket 关闭 → store.Store 数据库关闭`，配合 `draining atomic.Bool` 在收到 `SIGINT`/`SIGTERM` 时立刻令 `/readyz` 返回 `503`。
- **`server/e2e`（黑盒可靠性评估套件）**：独立于 `internal/` 生产包树，运行 Pass^5 轨迹验证（崩溃恢复、污点审批、百轮记忆压缩与跨模型故障切换）。

---

## 2. Go 包四层架构与 `depguard` 护栏

依赖严格由高层单向指向低层，全部边界由 `server/.golangci.yml` 中的 `depguard` 规则自动拦截。

| Layer | Package | 允许引用的内部包 | 职责边界 |
| :--- | :--- | :--- | :--- |
| Layer 0 | `pkg/protocol` | 无 | HTTP/WS Wire DTO（`types.gen.go`）、标准错误码、WebSocket 事件帧定义 |
| Layer 0 | `internal/config` | 无 | `PHILO_*` 与 `*_FILE` 引导环境变量加载及本地数据目录路径解析 |
| Layer 0 | `internal/domain` | 无 | 核心领域原语：Branded IDs、`Run`/`Approval` 状态机、单调 `TaintSet`、`/memories/` 路径规范与错误哨兵 |
| Layer 0 | `internal/idempotency` | 无 | Canonical JSON SHA-256 幂等摘要算法 |
| Layer 1 | `internal/telemetry` | `config`, `domain`, `pkg/protocol` | 结构化 `log/slog` 管道、`ContextHandler` 追踪字段提取、`RedactingHandler` 密钥/DSN 自动脱敏与宽事件容器 |
| Layer 1 | `internal/vault` | `config`, `domain` | AES-256-GCM AAD 绑定加解密与本地 `0600` + `O_NOFOLLOW` `vault.key` 密钥文件管理 |
| Layer 1 | `internal/auth` | `config`, `domain` | 常量时间 SHA-256 Bearer 令牌鉴权器与凭据解析 |
| Layer 1 | `internal/events` | `domain`, `pkg/protocol` | 会话实时事件推送契约与 Owner 隔离的 WebSocket 订阅分发中心（`events.Hub`） |
| Layer 1 | `internal/store` (`pgdb`, `sqlitedb`) | `config`, `domain`, `idempotency`, `migrations` | 统一 `Store` 门面（`store.Open` + `goose` 自动迁移 + PostgreSQL/SQLite 双引擎 `sqlc` + `memory_chunks` `pgvector`/FTS5 混合检索）；严禁耦合 `internal/vault` |
| Layer 1 | `internal/policy` | `domain`, `idempotency` | 工具调用风险分类、单调污点传播与目录边界校验门禁 |
| Layer 1 | `internal/hands` | `domain`, `idempotency`, `policy` | 本地 OS 沙箱（`sandbox-exec`/`bwrap`）与远程沙箱/编程任务驱动 |
| Layer 1 | `internal/llm` | `domain` | Anthropic / OpenAI Responses / OpenAI Chat 协议适配器、Catwalk 元数据与 `RoleRouter` |
| Layer 2 | `internal/context` | `domain`, `store` | 消费方 `TextSummarizer` 接口、Prompt 组装、旧工具输出清理与增量压缩检查点 |
| Layer 2 | `internal/memory` | `domain`, `context`, `store` | 消费方 `Embedder`/`Reranker`/`TextSummarizer` 接口、`/memories/` 树管理、混合检索与幂等归并 |
| Layer 2 | `internal/runtime` | Layer 0 + Layer 1 + `context`, `memory` | 拆分为控制面 `Service`（密钥加解密托管、端点探测、幂等消息接入、审批决策、定时任务与记忆编排）与后台 `Runtime` 执行引擎（Inbox 调度、租约心跳、Cron/Timer、孤儿恢复、模型工具循环） |
| Layer 3 | `internal/server` | `api`, `auth`, `config`, `domain`, `events`, `runtime`, `telemetry`, `pkg/protocol` | Echo v5 薄 HTTP/WS 传输适配器（实现 `api.gen.go` `ServerInterface`）、安全头/CORS/限流/Bearer 鉴权/宽事件日志中间件及 `/livez`、`/readyz`、`/openapi.yaml` |
| Root | `cmd/philo-server` | All server packages | 单向不可变组合根与 LIFO 优雅停机 |

### 禁用包名与构造铁律

1. 禁止创建泛化兜底包：`core`、`common`、`util`、`shared`、`base`、`misc`。
2. 消费方定义窄接口：`TextSummarizer` 归属 `internal/context`，`Embedder`/`Reranker` 归属 `internal/memory`，`SecretGetter`/`BindingResolver` 归属 `internal/llm`。
3. 不可变构造：通过显式 `Dependencies` 结构体一次性注入协作者，杜绝两阶段回填与非主入口调用标准库 `log`。

---

## 3. 核心工程机制

### 3.1 双引擎持久化（`goose` + `sqlc` + 混合检索扩展）

- **两段式嵌入式迁移（`server/migrations/`）**：
  - `00001_init.sql` 定义 16 张标准关系表，同时作为 `server/sqlc.yaml` 的 PostgreSQL 与 SQLite Schema 事实源，保障离线 `sqlc generate` 与 `sqlc diff` 零解析障碍；
  - `00002_memory_chunks.sql` 承载 PostgreSQL `pgvector` 扩展 + GIN `tsvector` 索引，以及 SQLite `FTS5` 虚拟表与同步触发器；启动时 `goose` 按序自动迁移。
- **SQLite 读写分离池**：`sqliteStore` 维持 `writer`（单连接 `_txlock=immediate`）与 `reader`（多连接 `_query_only=1`）双句柄，分别绑定 `wQueries`（含 `WithTx` 事务）与 `rQueries`，兼顾本地并发吞吐与事务隔离。
- **加密与持久化解耦**：`store` 仅存取密文列 `(nonce, ciphertext)`，AES-256-GCM AAD 加解密由 Layer 2 `runtime.SecretBox` / `runtime.Service` 统一托管。

### 3.2 OpenAPI 单一事实源与 Echo v5 契约守护

- `server/api/openapi.yaml` 驱动 `oapi-codegen` 生成 `server/pkg/protocol/types.gen.go`（模型）与 `server/internal/server/api.gen.go`（Echo v5 `ServerInterface`）；
- `server/api/openapi_test.go` 在 `go test ./...` 中强校验零漂移，任何手改生成文件或漏跑 `mise run gen:api` 均会直接触发单测失败。

---

## 4. 常用代码生成与验证命令

```bash
mise run gen            # 运行 OpenAPI (gen:api) 与 sqlc (gen:sqlc) 全部代码生成
mise run check:server   # 并行运行 golangci-lint (含 depguard)、sqlc diff 与 Go 单测
mise run check          # 并行运行 Go 与 Desktop 离线检查
mise run e2e            # 运行 Pass^5 可靠性套件（20 次隔离试验）
mise run build:server   # 编译 ./server/bin/philo-server

# 排查包依赖关系
go -C server list -f '{{.ImportPath}} -> {{.Imports}}' ./internal/... ./cmd/... ./pkg/...
```
