# dsh-plugin-patent-writing

面向 DeepSeek Harness（DSH）的发明专利技术交底书插件。插件由三部分组成：两个 DSH 技能（`patent-disclosure`、`diagram-design`）、一个可选的 MCP 中国专利检索服务（`go-patent-mcp`，MCP 服务版本 0.11.0），以及一个轻量的 Host 插件行。它帮助发明人和专利代理师把技术问题、结构、公式、算法、数据流程、状态控制、实施方式、效果依据和创新差异，整理成可供专业专利代理师使用的**填写前须知＋九段式正文＋附录**技术交底书，并支持功能点挖掘、技术方案评估、技术访谈与 ready 门禁的跨会话落盘流程。

插件不生成权利要求书、独立/从属权利要求、正式申请说明书、正式说明书摘要或请求书，也不判断授权概率或输出法律结论；正式法律文本由专业专利代理师撰写。MCP 检索结果只是可溯源的查新候选证据，不构成新颖性、创造性或法律结论。

## 在 DSH 中的位置与入口

| 组成 | 位置 / 入口 | 说明 |
| --- | --- | --- |
| Host 插件行 `dsh-plugin-patent-writing` | `cordis.patch.yml` | 轻量入口，`lib/index.js` 的 `apply` 为空，不注册模型工具，MCP 未启用时技能仍可用 |
| 技能 `patent-disclosure` | 安装到 `~/.dsh/skills/patent-disclosure` | 唯一的专利技能入口：功能点挖掘 → 技术方案评估 → 技术访谈 → 九段式交底书撰写 → 审查与交付 |
| 技能 `diagram-design` | 安装到 `~/.dsh/skills/diagram-design` | 通用技术报告绘图支持：系统图、流程图、状态图、连接图；不是专利或法律文书生成器 |
| MCP 服务 `go-patent-mcp` | `@deepseek-ai/dsh-mcp-manager/server` 行 `patent-mcp`（`serverName: patent`，stdio；GUI「连接器」面板只列出该行类型） | 暴露 `mcp__patent__search_cn_patents` 与 `mcp__patent__get_patent_detail` |

- 在 DSH Web 侧边栏的 **Plugins（插件）** 页点击 **Add plugin（添加插件）**，选择本仓库目录或构建出的 `.tgz`；或使用 CLI：`dsh plugin --profile <profile> add file:<tgz>`。
- 安装插件包后运行技能安装器把两个技能写入技能根目录（见下文「安装」）。安装器会清理旧版遗留的独立专利技能目录。
- 技能触发：新开会话后，在技能目录中选择 `patent-disclosure`，或直接提出发明专利技术交底书、专利查新、技术交底审查等请求；`diagram-design` 用于绘制技术图。
- MCP 工具在注册并重启/新开会话后出现在工具列表，名称为 `mcp__patent__search_cn_patents` 与 `mcp__patent__get_patent_detail`。

## 模型请求与数据行为

- **新增模型请求**：Host 插件行不注入系统提示、不注册工具。加载技能后，技能指令进入当前会话上下文；启用 MCP 后，模型请求中增加两个 MCP 工具的 schema 与调用结果。
- **发往外部的内容**：MCP 工具会把检索词或完整表达式、字段条件、日期范围、申请人或专利公开号发送到 `https://patents.google.com`（HTTPS；可为 MCP 子进程配置代理环境变量）。不发送本地文件，不携带账号或 API 密钥；MCP 服务本身不读写本地文件。
- **读取的本地内容**：技能只在用户要求时读取 workspace 中的材料；功能点挖掘会分层盘点用户指定的代码库。
- **写入的本地内容**：评估与挖掘产物写入 `<project>/candidates.md`、`<project>/assessment.md`、`<project>/reference/prior-art.md`、`<project>/reference/search-history.md`；撰写阶段生成 Word 交底书、可编辑附图源和导出图，位置由用户指定。
- **关闭后的变化**：取消插件或从技能根目录移除技能后，技能不再被会话加载；MCP 行禁用或移除后两个工具消失；已生成的文件不受影响。MCP 的进程内缓存与熔断状态随进程结束清空。

## 安装

### 前置条件

| 依赖 | 用途 | 最低版本 |
| --- | --- | --- |
| Node.js | 打包、技能安装、postinstall、诊断脚本 | 24.22.3+（24.x）或 26.13.1+（与 DSH 0.4 要求一致） |
| Go | 仅从源码构建 MCP 二进制时需要 | 1.25 |
| pnpm | 由 DSH 插件管理调用，安装 profile 依赖 | 随 DSH |
| Office / 图表工具 | 撰写阶段生成和渲染 Word 交底书与附图 | 随 DSH 技能环境 |

平台矩阵（`make release` 产物）：darwin/amd64、darwin/arm64、linux/amd64、linux/arm64、windows/amd64。

### 1. 安装插件包

```bash
npm test
npm pack --pack-destination dist-pack
dsh plugin --profile <profile> add file:<absolute-path>/dist-pack/dsh-plugin-patent-writing-<version>.tgz
```

- 也可以在 **Plugins（插件）** 页直接添加本地目录或压缩包。
- 需要随包分发离线二进制时，先执行 `make -C mcp release`（或 `npm run mcp:release`），`mcp/dist` 会打进 tarball。
- pnpm 10/11 默认拦截依赖构建脚本（`ERR_PNPM_IGNORED_BUILDS`）。处理方式任选其一：
  1. 在 `<DSH_HOME>/profiles/<profile>/pnpm-workspace.yaml` 加白名单后重跑安装：pnpm 11 用 `allowBuilds: { dsh-plugin-patent-writing: true }`，pnpm 10 用 `onlyBuiltDependencies: [dsh-plugin-patent-writing]`；
  2. 在已安装包目录手动构建当前平台二进制：`cd <pkg>/mcp && go build -trimpath -ldflags="-s -w -buildid=" -o dist/go-patent-mcp-<os>-<arch> ./cmd/patent-mcp`；
  3. 打包前执行 `make -C mcp release`，安装时直接使用包内 `mcp/dist`。

### postinstall 二进制准备顺序

`npm install`（或插件安装触发的 postinstall）按以下优先级准备当前平台的 MCP 二进制：

1. **随包分发**：`mcp/dist/go-patent-mcp-<os>-<arch>[.exe]` 已存在时直接使用；
2. **预编译下载**：从 `https://github.com/cloudsbit/dsh-patent-writing/releases/download/v<package version>/` 下载 `SHA256SUMS` 与对应二进制，按 SHA256 校验后使用；可用 `PATENT_MCP_DOWNLOAD_BASE` 指向自建镜像；
3. **源码构建**：本机有 Go ≥ 1.25 时执行 `go build`；
4. 全部失败：打印手动步骤，不使安装失败；设置 `PATENT_MCP_REQUIRE_BUILD=1` 时以失败退出。

环境变量：`PATENT_MCP_SKIP_DOWNLOAD=1` 跳过下载；`PATENT_MCP_SKIP_BUILD=1` 跳过下载和源码构建；`PATENT_MCP_DOWNLOAD_BASE=<url>` 替换下载基址；`PATENT_MCP_REQUIRE_BUILD=1` 要求必须准备成功。

跨平台启动器：`mcp/launcher/go-patent-mcp`（POSIX sh，macOS/Linux）与 `mcp/launcher/go-patent-mcp.cmd`（Windows）按平台选择 `mcp/dist` 下对应二进制并执行；二进制缺失时报错并提示 `npm run mcp:build`。

### 2. 安装技能目录

```bash
node "<pkg>/scripts/install-skills.mjs"
node "<pkg>/scripts/install-skills.mjs" --check
```

- 等价 npm 脚本：`npm run skills:install`、`npm run skills:check`。
- 默认安装到 `~/.dsh/skills`；用 `--target <dir>` 指定其他目录。若使用自定义 `DSH_HOME`，请显式传入 `--target "$DSH_HOME/skills"`。
- 安装器只安装 `diagram-design` 与 `patent-disclosure`，并移除旧版遗留的 13 个独立专利技能目录；`--check` 在缺失、过期或存在旧目录时以非零状态退出。
- 首次安装或升级后建议完整重启 DSH（或至少新开会话），确认技能目录刷新。

### 3. 注册 MCP 检索服务（可选）

```bash
cd "<pkg>"
node scripts/enable-mcp.mjs                # 写 $DSH_HOME/patent-mcp.cordis.yml（DSH_HOME 默认 ~/.dsh）
node scripts/enable-mcp.mjs --profile web  # 写 $DSH_HOME/profiles/web/patent-mcp.cordis.yml
node scripts/enable-mcp.mjs --out <path>   # 写到指定路径
node scripts/enable-mcp.mjs --print        # 只打印渲染后的 overlay
```

脚本读取 `mcp/patent-mcp.cordis.yml`，把 `__PLUGIN_ROOT__` 替换为当前平台的 launcher 绝对路径，生成 `@deepseek-ai/dsh-mcp-manager/server` 行 `patent-mcp`（`serverName: patent`、`transport: stdio`、`args: []`；该行类型不接受 `failOnStartupError`/`enabled`，启停用行自身的 `disabled` 字段）。声明为 manager 行而不是裸 `dsh-mcp-client` 行，GUI「连接器」面板才能列出并启停它。启用方式二选一：

- **单次启动**：`dsh web --patch "<rendered-file>"`（或 `dsh --profile <profile> --patch ...`）；
- **持久启用**：把渲染出的 `- insert:` / `- id: patent-mcp` 块合并进 `<DSH_HOME>/cordis.patch.yml`（所有 profile）或 `<DSH_HOME>/profiles/<profile>/cordis.patch.yml`（单个 profile），追加而不是覆盖已有行。

需要代理时，在该行 `config` 下增加 `env`（仅作用于 MCP 子进程；Go 的 `http.Proxy` 识别 `socks5://`，不支持 `socks5h://`）：

```yaml
        env:
          HTTPS_PROXY: socks5://127.0.0.1:65000
          HTTP_PROXY: socks5://127.0.0.1:65000
          NO_PROXY: localhost,127.0.0.1
```

`enable-mcp.mjs` 在缺少当前平台二进制时会打印 `npm run mcp:build` 提示，但不会阻止写入 overlay。

### 4. 验证

```bash
npm test                # 技能资产、模板、引用完整性检查
npm run skills:check    # 已安装技能是否为当前版本
npm run mcp:doctor      # 二进制、launcher、stdio 握手、工具注册
```

- `mcp:doctor` 依次检查 `mcp/dist` 当前平台二进制、launcher、`initialize` 握手与 `search_cn_patents` / `get_patent_detail` 是否注册。
- 手动 stdio 冒烟（不依赖 DSH）：

```bash
printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"s","version":"0"}}}\n' \
  | <pkg>/mcp/launcher/go-patent-mcp | head -c 200
# 期望输出包含 "serverInfo":{"name":"go-patent-mcp",...}
```

- 新会话中确认工具列表出现 `mcp__patent__search_cn_patents` 与 `mcp__patent__get_patent_detail`，技能目录出现 `patent-disclosure` 与 `diagram-design`。
- 真实检索需要能访问 `patents.google.com`：例如调用 `search_cn_patents(title="容灾", abstract="Kubernetes")`；响应 `parse_ok: true` 表示解析成功，`blocked: true` 表示通道被拦或熔断，不代表零命中。

### 5. 升级

重新安装新版 tgz 或目录后，重跑 `<pkg>/scripts/install-skills.mjs` 刷新技能。MCP 行指向 launcher，包路径不变时无需改动；若二进制有更新，重跑 postinstall 或手动构建；用 `npm run mcp:doctor` 复核。

## 技能 `patent-disclosure`

唯一的专利技能入口。完整流程覆盖功能点挖掘、技术方案评估、技术访谈与 ready 门禁、九段式交底书撰写、审查与交付，不生成权利要求或正式申请文件。

### 工作流程

1. **阶段 -1：功能点挖掘（可选入口）**。用户带来的是代码库、产品或系统而非成型点子时，按 `references/feature-mining.md` 分层盘点 workspace，产出带机制级特征、代码证据位置、事实分级和披露线索的候选台账 `candidates.md`，逐条复述并确认优先级后移交评估。挖掘是技术盘点，不判断可专利性。
2. **第一阶段：技术方案评估**。按 `references/technology-assessment.md` 执行：事实澄清与客体初筛、明确评估对象与拟申请类型、MCP 查新（同义词扩展、至少两组不同侧重的查询、检索收口）、逐项对比、三步法创造性论证、实用性与充分公开核查，给出三档建议（建议写 / 收窄后写 / 不建议写）或暂缓评估，并随附统一边界尾注。不输出授权概率或法律结论；线索级命中不构成已核实的否定依据。
3. **第二阶段：技术访谈与 ready 门禁**。按 `references/interview-and-ready-gate.md` 围绕五方对齐逐轮提问；ready 门禁（五个核心维度齐全、缺点/问题/效果条数偏差不超过 1、复述确认）未通过前不进入撰写。已有完整材料的委托可由用户明确确认跳过访谈。
4. **撰写**：建立内部事实底稿与技术模型，按九段式模板组织正文；正文只保留已确认技术事实与必要实施条件，内部事实分级、审核状态、工具记录和证据管理不进入外部正文。
5. **审查与交付**：按可实现性、术语一致性、缩写、效果边界和图文一致性检查，按 P0/P1/P2 输出问题；默认交付 Word 交底书（A4、九段式）、可编辑附图源、导出图和必要附录。

### 落盘结构与恢复

```text
<project>/
  candidates.md              # 候选台账；评估状态与检索结论回写到对应候选行
  assessment.md              # 逐候选评估展开：检索收口、逐项对比、三步法论证、
                             #   三档建议或暂缓、边界尾注、待补项与恢复条件
  reference/
    prior-art.md             # 对比文件账本（编号、来源、日期依据、时间资格、特征位置、不确定项）
    search-history.md        # 每轮检索式、渠道、日期、命中数、被拦/失败记录与后续动作
```

- 评估状态机只落盘在 `assessment.md`：未评估 → 评估中 → 已形成建议 / 暂缓评估；新文献、时间更正、特征或申请类型变化、效果依据改变时转为待重评；补证达到恢复条件后回到评估中并实际复核受影响环节。
- 每个候选的评估记录包含：方案标识、拟申请类型、判断日期、证据记录版本、评估版本、状态、检索收口、逐项对比、建议、待补项与恢复条件、下一步。缺少任一字段按记录不完整处理。
- 跨会话恢复时读取 `candidates.md`、`assessment.md` 与 `reference/` 账本，核对方案版本、证据版本与当前材料是否漂移；缺少历史记录的按未评估处理。
- `assessment.md` 与后续交底书正文引用的每个公开号都必须能在 `reference/prior-art.md` 中查到；零命中结论必须有 `search-history.md` 支撑。

### 九段式正文与内部参考模块

正文固定采用「填写前须知＋九段式正文＋附录」：

1. 发明创造的技术方案名称
2. 技术方案应用的技术领域
3. 背景技术
4. 本发明内容
5. 本发明技术方案的优点
6. 本发明的其他替代方案
7. 附图及附图说明
8. 具体实施方式
9. 主要创新点及代理师重点关注内容

二级结构按技术类型选择：硬件与测试型、硬件/算法/边缘推理型、有状态模型与实时系统型。附录建议包含：附录 A 术语、缩写和符号表；附录 B 参考资料；附录 C 需要确定的技术参数。

技能内参考模块与模板（同一技能的参考文件，不是独立技能或法律申请阶段）：

- `references/corpus-derived-writing-rules.md`：三份人工校准交底书提炼的九段式结构、三类二级结构和段落写法
- `references/section-language-patterns.md`：技术领域、背景、数据流、硬件连接、公式、状态、效果和替代方案的行文范式
- `references/figure-and-table-patterns.md`：结构图、流程图、时序图、状态图、图注和允许使用的技术表格
- `references/feature-mining.md`：阶段 -1 功能点挖掘与落盘结构
- `references/technology-assessment.md`：第一阶段技术方案评估、评估记录格式与状态机
- `references/interview-and-ready-gate.md`：第二阶段技术访谈与 ready 门禁
- `references/research-and-prior-art.md`：检索式、来源优先级、对比文件账本与差异分析
- `references/technical-writing-and-evidence.md`：技术建模、九段式写作、公式、效果与验证
- `references/data-model-disclosure.md`：机器学习、强化学习、数据平稳化、训练与在线推理专项检查
- `references/figures-and-delivery.md`：黑白附图、Word 结构与导出检查
- `references/review-and-handoff.md`：技术审查、术语、可实现性、充分公开与代理交接清单
- `assets/technical-disclosure-template.md`：可直接填写的九段式正文与附录模板

### 技能 `diagram-design`

通用技术报告绘图支持，用于系统图、流程图、状态图和连接关系图，优先使用 Graphviz / Mermaid / HTML，保持黑白、可编辑和可验证。它不是专利技能，也不生成法律文书。

## MCP 工具参考：`go-patent-mcp` 0.11.0

独立 Go MCP stdio 服务，位于 `mcp/`，通过 Google Patents 网页索引的 XHR JSON 端点检索中国专利公开文献，并抓取单件详情页。**不是 CNIPA 官方 API**；结果不保证完整性，不构成新颖性、创造性或法律结论。**零命中不等于不存在**：可能是访问被拦（查看 `blocked` / `parse_ok`）或申请处于 18 个月公布盲区内。正式交底前请在 CNIPA 官方公布库（epub.cnipa.gov.cn）复核原文。

### `search_cn_patents`

至少提供 `query`、`title`、`abstract`、`claims`、`applicant` 之一。

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `query` | string | - | structured 模式下为技术关键词，按 `term_mode` 匹配；`raw_expression=true` 时为完整 Google Patents 表达式，原样透传（语法错误由调用方负责） |
| `title` / `abstract` / `claims` | string | - | 映射为 `(ti)` / `(ab)` / `(clm)` 字段操作符 |
| `applicant` | string | - | 申请人/受让人，映射为 `(pa)`，可用于竞对监控 |
| `term_mode` | enum | `phrase` | `phrase`：精确短语（高精度）；`terms`：按空白拆词、各自加引号后以 AND 连接（查新主流程推荐，召回更好） |
| `raw_expression` | bool | `false` | 高级模式：`query` 作为完整表达式透传；`date_from`/`date_to`/`date_field` 仍生效；拒绝同时传入 `title`/`abstract`/`claims`/`applicant` |
| `limit` | number | `10` | 1–50 |
| `page` | number | `1` | 1–100，1 起始页码 |
| `date_from` / `date_to` | string | - | `YYYY-MM-DD`；上游日期操作符包含边界当天，需要排除当天时把 `date_to` 设为次日；`date_from` 不得晚于 `date_to` |
| `date_field` | enum | `filing` | `filing` / `publication` / `priority`；按申请日过滤会排除 18 个月内未公开的申请 |
| `sort_by` | enum | `relevance` | `relevance` 或 `newest` |

- 所有查询都追加 `country:CN`。structured 模式会转义字段值、加引号并按字段与查询组合，避免用户输入的括号、引号或布尔运算符破坏表达式。
- 返回 JSON 包含：`query`、`expr`（实际执行的完整表达式）、`search_url`、`source`、`retrieved_at`、`page`、`per_page`、`total_results`、`total_pages`、`count`、`results`、`parse_ok`、`parse_warnings`、`blocked`、`blocked_reason`、`notice`。
- `results` 每条包含：`publication_number`、`title`、`snippet`（检索片段，**不是完整专利摘要**；引用前用 `get_patent_detail` 取全文）、`applicant`、`inventors`、`filing_date`、`publication_date`、`priority_date`、`pdf_url`、`patent_url`。

### `get_patent_detail`

| 参数 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `publication_number` | string（必填） | - | 如 `CN123456A`、`US2024000123A1`，会做格式校验 |
| `claims_limit` | number | `20` | 0–100；0 表示返回全部权利要求 |

返回 JSON 包含：`publication_number`、`title`、`abstract`、`claims`、`claims_total`、`claims_parse_ok`、`claims_parse_warnings`、`legal_status`、`legal_status_confidence`、`legal_events`、`applicant`、`inventors`、`filing_date`、`publication_date`、`priority_date`、`classifications`、`backward_citations`、`similar_documents`、`family`、`detail_url`、`pdf_url`、`source`、`retrieved_at`、`parse_ok`、`parse_warnings`、`blocked`、`blocked_reason`、`notice`。

字段由 Google Patents 详情页尽力解析，可能缺失。`legal_status` 只是时间线最后一条事件的标题（DOM 顺序不保证时间顺序、且不是 CNIPA 数据），应读取 `legal_events` 并复核官方文本；权利要求以官方文本为准。

### 可靠性语义

- `blocked: true`：上游返回 HTTP 401/403/429/5xx、HTML 挑战或同意页、空响应、无法解析的载荷、响应体超过 8 MiB、或熔断器开启。此时结果列表不能作为「无现有技术」的证据；请检查 `blocked_reason`，配置代理或稍后重试。
- `parse_ok: false`：载荷可读但结构与预期不符（上游 schema 变更），同样不可作为零命中证据。
- `parse_warnings`：不阻断结果但削弱置信度的结构异常（schema 漂移、条目缺少公开号、权利要求解析不完整等）；「零命中」结论必须与告警一并说明。
- `claims_parse_ok` / `claims_parse_warnings`：页面有权利要求标记但提取数量少于声明数量或未提取到时为 false。
- `source` 固定标注为 Google Patents 网页索引（非 CNIPA 官方 API）；`notice` 随响应附带覆盖范围与复核提示。
- 网络错误、HTTP 408/429/5xx 自动重试最多 3 次；HTTP 401/403 与其他 4xx 不重试；stdout 保留给 MCP 协议，诊断 WARN 输出到 stderr。

### 防封锁机制（v0.7.0）

Google Patents 对短时间高频请求会按出口 IP 返回 503/429 甚至临时封禁。所有工具共享同一套防护层（`mcp/internal/patent/guard.go`）：

1. **响应缓存**：以完整请求 URL 的 SHA256 为 key，搜索结果缓存 24 小时、详情页缓存 7 天；进程内内存缓存最多 512 条，重启清空；命中缓存不发上游请求，也不占用限流配额。
2. **singleflight 并发去重**：多个并发的相同查询/详情请求合并为一次上游调用，其余等待共享结果。
3. **全局限流**：并发 1（串行）+ 相邻上游请求最小间隔 10 秒（约 6 次/分钟；搜索与详情共享同一配额）。
4. **熔断器**：任一请求收到 503/429 即暂停全部上游请求，暂停时长按连续失败次数递增为 60 秒 → 3 分钟 → 10 分钟 → 30 分钟（429 带 `Retry-After` 时以其为准），收到 200 复位；熔断期间所有请求快速失败，`blocked_reason` 含 `circuit breaker open for <剩余时长> ...`，不发送探测请求。
5. **退避与 Retry-After**：请求内重试使用从 15 秒起、封顶 2 分钟的指数退避，并加 0–20% 抖动；429 优先遵守 `Retry-After`（重试等待封顶 30 秒）；传输层错误退避重试但不触发熔断。

调用方遇到 `blocked: true` 且 `blocked_reason` 含 `circuit breaker open` 时不要立即重试，等待暂停结束后再发起。

### 传输与配置注意

- 传输为 MCP stdio；stdout 只用于协议，诊断信息写入 stderr。
- Google Patents 的 `/xhr/query` 端点要求嵌套参数形式 `?url=<双层百分号编码的 expr=...>`；v0.6.3 及之前的顶层 `?expr=` 会被 400 拒绝，当前版本已修正。
- 出口受限环境可为 MCP 子进程注入 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY`；`go-patent-mcp` 的 HTTP 客户端使用 Go `http.ProxyFromEnvironment`，支持 `socks5://`，不支持 `socks5h://`。

## 构建与发版

```bash
npm test                       # 技能资产、模板与引用完整性检查
make -C mcp test               # go test + go vet
npm run mcp:build              # = make -C mcp binaries：构建当前平台二进制到 mcp/dist
npm run mcp:release            # = make -C mcp release：交叉编译 5 平台 + SHA256SUMS
npm pack --pack-destination dist-pack
```

- 构建参数统一为 `-trimpath -ldflags "-s -w -buildid="` 与 `CGO_ENABLED=0`（纯静态）。
- 当前 `package.json` 版本为 0.7.3，MCP 服务版本为 0.11.0（`mcp/internal/patent/provider.go` 的 `Version` 常量）；两者独立演进，发版前按需对齐。
- 仓库内补充文档（未随 npm 包分发）：`docs/INSTALL.md`（更细的打包、安装、pnpm 白名单与发版步骤）、`mcp/README.md`（MCP 工具 schema、可靠性语义、跨平台分发与 roadmap）、`docs/EPUB-MCP-FEASIBILITY.md` 与 `epub-poc/`（EPUB 检索通道可行性调研，不是随包功能）。
- 已移除的旧版独立专利技能：`patent-init`、`patent-loop`、`patent-research`、`patent-experiment`、`patent-chapters`、`patent-writing-quality`、`patent-de-ai`、`patent-effect-contrast`、`patent-figure-design`、`patent-claims`、`patent-application`、`patent-review`、`patent-services`。其中有用的规则已合并进 `patent-disclosure`，安装器会清理这些旧目录。

## 已知限制

- MCP 仅覆盖 Google Patents 网页索引，不覆盖非专利文献；受上游索引、排序、反爬与 18 个月公布盲区影响，零命中或被拦都不能证明不存在现有技术。
- 检索与详情请求全局限流约 6 次/分钟，批量查新需要耐心；被拦时等待熔断结束或配置代理。
- 详情字段为尽力解析，法律状态与权利要求须在官方库复核；`legal_status` 仅为低置信提示。
- 没有授权概率、法律意见、权利要求或正式申请文件生成能力；交底书仍需专业专利代理师审核与撰写。
- `package.json` 声明 `engines.dsh: ^0.4.0-rc.1`，只加载到 DSH 0.4.0-rc.1 及之后的 0.4.x；技能按 DSH 0.4 的技能/Office（`office` 技能与 `document_render`、`document_convert`、`document_recalculate` 工具）/图表工具环境编写。

## 设计原则

- 技术交底固定采用「填写前须知＋九段式正文＋附录」，不把论文或研究报告作为交付定位。
- 九段骨架固定，二级结构按硬件测试型、边缘算法型或有状态实时系统型变化。
- 正文区分总体方案与具体实施方式，先让代理师理解主链，再给出可复现细节。
- 术语、缩写、完整可实现性和充分公开均有明确检查门禁；公式必须有变量、单位、假设和适用范围；算法必须说明输入、判据、状态和失败路径。
- 机器学习方案必须额外说明数据、标签、训练、在线推理、版本和验证依据。
- 内部事实分级和审核信息不进入外部交底；外部正文只写技术方案、必要实施条件和需测定的参数。
- 表格只用于模块关系、参数、数据字段、状态迁移、测试矩阵和符号定义，不包装叙述性论证。
- 附图分别表达结构、流程、时序、状态或部署；图号、图注、正文引用和实际图片必须一致。
- 未完成的检索、测试和样机不阻止交底撰写，但不能被写成已完成结果；参考其他专利只借鉴版式，不复制权利要求或正式申请内容。
- 一个插件只保留一个专利技能入口，内部参考文件不是独立阶段。

## 许可证与来源

本项目使用 MIT License。工作流组织参考了 Aurify 公共仓库，具体见 `THIRD_PARTY_NOTICES.md`。技能文本为适配 DSH 当前插件、Office 与图表工具环境而重写。
