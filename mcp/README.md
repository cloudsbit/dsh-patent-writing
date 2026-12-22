# go-patent-mcp

独立 Go MCP Server，提供 `search_cn_patents`，用于 DSH / `dsh-patent-writing` 的中国专利查新候选检索。

> 重要：通过 Google Patents 网页索引（XHR JSON 端点）检索，不是 CNIPA 官方 API；结果不保证完整性，不构成新颖性、创造性或法律结论。**零命中不等于不存在**：可能是访问被拦（看 `blocked`/`parse_ok`）或申请在 18 个月公布盲区内。正式交底前请在 CNIPA 官方公布库(epub.cnipa.gov.cn)复核原文。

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
- 网络错误/429/5xx 自动重试最多 3 次，退避 2s/4s；stdout 保留给 MCP 协议，诊断 WARN 输出到 stderr。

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
