# go-patent-mcp

独立 Go MCP Server，提供 `search_cn_patents`，用于 DSH / `dsh-patent-writing` 的中国专利查新候选检索。

> 重要：通过 Google Patents 网页索引（XHR JSON 端点）检索，不是 CNIPA 官方 API；结果不保证完整性，不构成新颖性、创造性或法律结论。**零命中不等于不存在**：可能是访问被拦（看 `blocked`/`parse_ok`）或申请在 18 个月公布盲区内。正式交底前请在 CNIPA 官方公布库(epub.cnipa.gov.cn)复核原文。

## MCP 协议层（v0.11.0）

v0.11.0 起协议层从 `mark3labs/mcp-go` 迁移到官方 SDK `github.com/modelcontextprotocol/go-sdk`（v1.8.0，低层 `Server.AddTool` API）：工具输入 schema 手动管理（`cmd/patent-mcp/schemas.go`），输入校验、错误语义与 JSON 输出格式保持不变，对客户端可见的 tools/list 与工具行为逐字节兼容。

## 工具 schema (v0.3)

### get_patent_detail

- `publication_number` (required string): 如 `CN123456A`、`US2024000123A1`
- `claims_limit` (optional number): 返回权利要求条数上限（0=全部，默认 20）

返回 JSON 包含摘要、权利要求（claims/claims_total）、法律状态与事件时间线、申请人、发明人、申请/公开/优先权日、IPC/CPC 分类、引用文献（backward_citations）、相似文献（similar_documents）、全球同族（family）、详情与 PDF URL，以及与检索相同的 `parse_ok`/`blocked`/`blocked_reason` 语义。用于在交底书引用前核验 search_cn_patents 命中的候选文件。

### search_cn_patents

- `query` (optional string): structured 模式（默认）下为技术关键词，按 `term_mode` 匹配；`raw_expression=true` 时为完整 Google Patents 表达式，原样透传（语法错误由调用方负责），**日期参数仍然生效，字段参数会被拒绝**
- `term_mode` (optional string): `phrase`（默认，精确短语，高精度）/ `terms`（按空白拆词、各自加引号后 AND 连接，**查新主流程推荐，召回更好**；同义词请由 Skill 生成多组独立检索式，不要靠 OR 堆一个查询）
- `raw_expression` (optional bool): 高级模式开关；structured 模式负责转义、引号与逻辑组合
- `title` / `abstract` / `claims` (optional string): 分别映射为 `(ti)`/`(ab)`/`(clm)` 字段操作符
- `applicant` (optional string): 申请人/受让人，映射 `(pa)`，可用于竞对监控（如 `pa:申请人名 + 公开日区间`）
- `limit` (optional number): 1–50，默认 10
- `page` (optional number): 1 起始页码；响应含 `total_results`/`total_pages` 判断是否有后续页
- `date_from` / `date_to` (optional string): `YYYY-MM-DD`
- `date_field` (optional string): 日期口径 `filing`(默认) / `publication` / `priority`。注意按申请日过滤会把 18 个月内未公开的申请排除，评估盲区时请改用公开日或放宽
- `sort_by` (optional string): `relevance` 或 `newest`

返回 JSON 包含 `query`, `expr`(实际执行的完整表达式), `search_url`, `source`, `retrieved_at`, `page`, `total_results`, `total_pages`, `count`, `results`, `parse_ok`, `parse_warnings`, `blocked`, `blocked_reason`, `notice`。结果字段包括公开号、标题、**snippet（检索片段，非完整专利摘要；引用前用 get_patent_detail 取全文）**、申请人、发明人、申请日、公开日、优先权日、PDF 与详情 URL。

## 可靠性语义

- `blocked: true`：上游返回 HTTP 403/429/5xx、HTML 挑战/同意页、空响应或无法解析的载荷。此时结果列表不可作为"无现有技术"的证据；代理（`HTTPS_PROXY` 等环境变量）与稍后重试。
- `parse_ok: false`：载荷可读但结构与预期不符（上游 schema 变更），同样不可作为零命中证据。
- 网络错误/429/5xx 自动重试最多 3 次；stdout 保留给 MCP 协议，诊断 WARN 输出到 stderr。

## 防封锁机制（v0.7.0）

Google Patents 对短时间高频请求会按出口 IP 返回 503/429 甚至临时封禁（首页也 503）。v0.7.0 起所有工具共享同一套防护层（`internal/patent/guard.go`），把总请求量压到人工浏览的水平：

1. **响应缓存**：以完整请求 URL 为 key（sha256）。搜索结果缓存 24h，详情页缓存 7 天；命中缓存不发任何上游请求。v0.10.0 起缓存分两层：内存 LRU（512 条，热路径）+ SQLite 持久层（跨进程/跨会话存活，见下节）。
2. **singleflight 并发去重**：多个并发的相同查询/详情请求合并为一次上游调用，其余等待共享结果。
3. **全局限流**：并发 1（串行）+ 相邻请求最小间隔 10 秒（≈6 次/分钟，搜索与详情共享同一配额）。
4. **熔断器（circuit breaker）**：任一请求收到 503/429 即触发全服务暂停，梯度为 60s → 3min → 10min → 30min（按连续失败次数递增，收到 200 复位）。熔断期间所有请求**快速失败**并在 `blocked_reason` 中说明剩余暂停时长，不做探测请求去"试探"封锁是否解除——避免把临时封禁打成永久封禁。
5. **退避与 Retry-After**：请求内重试（最多 3 次）使用 15s 起的指数退避（封顶 2min）+ 0–20% 抖动；429 优先遵守 `Retry-After`（封顶 30s）。

对调用方（Skill/prompt）的影响：遇到 `blocked: true` 且 `blocked_reason` 含 "circuit breaker open" 时，**不要立即重试**——等待熔断暂停结束后再发起；同样的查询在 24h 内重复发起会直接命中缓存，不计入限流配额。修改以上阈值请调整 `guard.go` 顶部常量。

另外注意：Google `/xhr/query` 端点把整个检索状态放在 `url` 参数里：`?url=q%3D<编码后的 q 表达式>%26country%3DCN%26after%3Dpublication%3A20200101...`。`q=` 承载字段表达式，country/after/before/sort/page/num 是独立的内部参数；顶层 `expr=` 或把 `country:CN`/`after:` 写进 `q` 都会被 Google 忽略（v0.6.3 顶层 `?expr=` 直接 400，v0.7.0 的 `expr=` 嵌套写法返回 200 但结果未过滤——v0.9.0 修正为 `q=` 格式）。非 ASCII 字符在 url 参数里是双重百分号编码（如 备份 → `%25E5%25A4%2587%25E4%25BB%25BD`），`page` 为 0 起始（page=1 是第二页）。

## 结构化错误与诊断（v0.8.0）

v0.8.0 把"上游不可用"从一段文字升级为机器可读契约，防止 Agent 在封锁期间反复调用：

- **结构化错误**：`search_cn_patents` / `get_patent_detail` 在 blocked 时额外返回 `error` 对象 `{code, message, provider, retryable, retry_after_secs}`。错误码：`GOOGLE_PATENTS_TEMPORARILY_UNAVAILABLE`（503/408 或熔断中）、`GOOGLE_PATENTS_RATE_LIMITED`（429）、`GOOGLE_PATENTS_FORBIDDEN`（403，不自动重试）、`GOOGLE_PATENTS_CHALLENGE_PAGE`（200 但实为 HTML 挑战页）、`GOOGLE_PATENTS_PARSE_ERROR`、`GOOGLE_PATENTS_TRANSPORT_ERROR`。熔断期间 `retry_after_secs` 直接取熔断剩余秒数。
- **Agent 防重复调用约束**：两个工具的描述都写明——收到 TEMPORARILY_UNAVAILABLE / RATE_LIMITED 时，在 `retry_after_secs` 内不得再次调用，应告知用户或改用其他数据源。
- **`diagnose_patent_provider` 工具**：低频探测（结果缓存 5 分钟，不带任何 cookie/凭据，不绕过熔断器），输出代理配置与连通性、`google.com` 与 `patents.google.com` 各自状态、熔断状态，以及 `diagnosis` 判定：`network_or_proxy_failure`（代理/网络不通）、`domain_specific_upstream_failure`（google.com 正常但 patents 域拒绝——即"域名级故障，不能断言整个 IP 被封"）、`breaker_cooldown`（上游已恢复但熔断还在冷却）、`upstream_ok`。

## 多 Provider 架构（v0.9.0）

v0.9.0 起检索不再绑定 Google Patents：`internal/patent/provider.go` 定义 `Provider` 接口（`Name/Search/FetchDetail/Configured/Status`），`router.go` 的 `ProviderRouter` 按优先级串联多个数据源并合并结果，任一 Provider 不可用时自动切换到下一个。

- **Provider 优先级**：EPO OPS（官方机器可读 API，主）→ Google Patents（网页索引，辅助）。
- **启用 EPO OPS**：设置环境变量 `EPO_OPS_CONSUMER_KEY` / `EPO_OPS_CONSUMER_SECRET`（在 developers.epo.org 免费注册后获得）。未配置时该 Provider 状态为 `provider_not_configured`，路由器自动跳过。
- **EPO 检索语法**：structured 模式的字段词映射到 EPO CQL：`ti=`、`ab=`、`cl=`、`pa=`，多词用空格连接；terms 模式按词分别加引号（`ti="增量备份"`）。返回项按公开号解析国别/种类代码/日期/标题/摘要/申请人/发明人，并映射为与 Google 相同的结果结构。
- **结果合并**：多个 Provider 都返回结果时按公开号去重合并，`sources` 字段记录各 Provider 的命中数；结果中带 `provider` 字段标明来源。
- **失败转移**：某 Provider 返回 blocked/错误时自动尝试下一个；全部失败时返回 `error.code = "PATENT_PROVIDERS_UNAVAILABLE"` 并列出各 Provider 的失败原因。参数校验类错误不会触发转移。
- **诊断**：`diagnose_patent_provider` 输出 `provider: "router"`，包含 `active_provider`、各 Provider 的状态（`provider_statuses`）和路由器级 `diagnosis`（全部正常 → `upstream_ok`；全部不可用 → `all_providers_unavailable`；部分可用 → `degraded`）。
- **注意**：EPO OPS 的中国专利全文/摘要覆盖以官方索引为准，检索结果用于查新候选，正式引用前仍需在 CNIPA 官方库复核原文。

## 本地 SQLite 缓存（v0.10.0）

v0.10.0 把响应缓存从"仅内存"扩展为"内存 + SQLite 持久层"：MCP 进程退出、DSH 会话重启后，之前检索过的查询和专利详情仍然命中，不再重复请求上游（减少 503 熔断触发，也保留历史结果供复查）。

- **驱动**：`modernc.org/sqlite`（纯 Go，无需 CGO），`CGO_ENABLED=0` 下 5 平台交叉编译不受影响，二进制体积基本不变（约 12 MB）。
- **默认路径**：`<os.UserCacheDir()>/go-patent-mcp/cache.db`（Linux `~/.cache/go-patent-mcp/cache.db`，macOS `~/Library/Caches/go-patent-mcp/cache.db`，Windows `%LocalAppData%\go-patent-mcp\cache.db`）。
- **环境变量**：
  - `PATENT_CACHE_PATH=<file>`：自定义数据库路径；设为 `off` 关闭持久层
  - `PATENT_CACHE_DISABLED=1`：关闭持久层（仅内存缓存）
- **表结构**：`cache(key TEXT PRIMARY KEY, url TEXT, body BLOB, created_at INTEGER, expires_at INTEGER, hits INTEGER)`，key 为请求 URL 的 sha256，url 列为原始请求 URL（便于用 sqlite3 直接查看），hits 记录命中次数。
- **读写策略**：先查内存，未命中再查 SQLite 并以剩余 TTL 回填内存；写入时同时写两层。WAL 日志 + `busy_timeout(5000)` 支持多进程/多会话共享同一文件；`journal_mode=WAL`、`synchronous=NORMAL`。过期行在打开时和每次写入时清理；总行数上限 2000，超出按 `created_at` 淘汰最旧。
- **降级**：数据库无法打开（路径不可写、文件损坏等）时向 stderr 打一行 `patent-mcp: persistent cache disabled: ...` 并退回纯内存缓存，不影响工具可用性。
- **诊断**：`diagnose_patent_provider` 输出新增 `cache: {persistent, path, entries, bytes}`，可用于确认持久层已启用及当前条目数。
- **测试**：`cache_sqlite_test.go` 覆盖 写入→关闭→重开命中、过期清理、上限淘汰、guard 跨实例回填、环境变量禁用、默认路径解析；包级 `TestMain` 默认设置 `PATENT_CACHE_DISABLED=1`，测试不会碰用户真实缓存文件。
- **说明**：缓存的是上游原始响应体（搜索结果/详情页 XML 或 JSON），不含凭据；多 Provider 共用同一张表（key 含完整请求 URL，EPO 与 Google 互不冲突）。

## Build / run

```bash
make            # 一键编译当前平台：产物 bin/go-patent-mcp（约 8MB）
make binaries   # 编译当前平台二进制到 dist/go-patent-mcp-<os>-<arch>（launcher 使用的位置）
make release    # 交叉编译全平台矩阵 + SHA256SUMS（发版用）
make test       # go test + go vet
make tidy clean # 依赖整理 / 清理产物
```

Server uses MCP stdio transport. Configure DSH as a stdio MCP subprocess, command pointing to the absolute binary path. Keep stdout reserved for MCP protocol; diagnostics go to stderr. 出口受限环境请为子进程注入代理环境变量。

## 跨平台支持（Windows / Linux / macOS）

三件套结构，让 DSH MCP 配置在三个操作系统上保持同一条 command 路径：

1. **交叉编译矩阵**（`make release`）：darwin/amd64、darwin/arm64、linux/amd64、linux/arm64、windows/amd64，产物在 `mcp/dist/go-patent-mcp-<os>-<arch>[.exe]`，附 `SHA256SUMS`；统一 `-trimpath -ldflags "-s -w -buildid="` 与 `CGO_ENABLED=0`（纯静态，跨发行版可运行）。
2. **平台无关启动器**：`mcp/launcher/go-patent-mcp`（POSIX sh，macOS/Linux）与 `mcp/launcher/go-patent-mcp.cmd`（Windows）按 `uname`/`%PROCESSOR_ARCH%` 语义选择 dist 下对应二进制并 exec；二进制缺失时报错并提示 `make binaries`。
3. **发布分发**（三选一，按体积与网络条件取舍）：
   - **随包分发**：npm `files` 加 `mcp/dist` 与 `mcp/launcher`——安装即用、离线可用，代价是包体约 5×8MB；
   - **postinstall 下载**：按 `process.platform`/`process.arch` 从发布 URL 下载对应二进制并校验 SHA256SUMS——包体小，但要求安装时能出网；
   - **源码构建**：仅分发 `mcp/` Go 源码，安装时 `make binaries`——要求用户装有 Go ≥1.25。

## DSH MCP config example（三平台同一写法，指向启动器；`enable-mcp.mjs` 支持 `--profile <name>` 且尊重 `$DSH_HOME`）

```yaml
mcpServers:
  go-patent:
    command: <plugin-root>/mcp/launcher/go-patent-mcp        # macOS / Linux
    # command: <plugin-root>\mcp\launcher\go-patent-mcp.cmd # Windows
    args: []
```

The config format is illustrative; DSH's installed MCP client configuration contract should be followed. Windows 下若宿主不认 `.cmd` 后缀，可直接指向 dist 里的 `go-patent-mcp-windows-amd64.exe`。

## Layout

- `cmd/patent-mcp`: executable entrypoint and MCP tool registration
- `internal/patent`: expression/URL construction, HTTP client with retry, JSON parser and result model

## DSH 自动接入

```bash
npm install          # postinstall：优先用随包 dist 二进制；缺省时用本机 go 直接构建（需 Go >= 1.25）；PATENT_MCP_SKIP_BUILD=1 跳过、PATENT_MCP_REQUIRE_BUILD=1 失败即退出
npm run mcp:enable   # 渲染 mcp/patent-mcp.cordis.yml 到 ~/.dsh/patent-mcp.cordis.yml（stdio，command 指向 launcher），打印 dsh web --patch 用法
```

overlay 注册的是 `@deepseek-ai/dsh-mcp-client` 行（`transport: stdio` + `command`/`args`），与 DSH 官方 MCP 接入契约一致；启动后确认工具以 `mcp__patent__search_cn_patents` / `mcp__patent__get_patent_detail` 出现在工具列表。

## Roadmap

1. 以真实抓包样例补充 xhr/query fixture 测试（当前 fixture 为手工构造，字段名需在可出网环境用真实响应核对）。
2. 原始响应与检索 URL 存档（save_raw_dir 参数或环境变量），供交底书附录回溯核验。
3. 检索矩阵批查工具（同义词/多检索式聚合命中统计，按公开号合并），配合 patent-disclosure skill 的"每功能点多组同义检索"协议。
4. 请求限速与短期查询缓存（相同 query/page/日期口径复用结果）。
5. 限速与礼貌抓取策略、缓存；如被 Google 反爬拦截，评估 fallback 到 CNIPA 官方库或代理出口。
