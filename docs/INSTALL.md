# 打包与安装指南（dsh-plugin-patent-writing）

本文记录把插件从源码到"在 DSH Web 中可用"的完整步骤，含 Windows / Linux / macOS 差异与已验证的踩坑点。所有命令在仓库根目录执行。

## 0. 前置条件

| 依赖 | 用途 | 最低版本 |
| --- | --- | --- |
| Node.js | 插件打包、技能安装脚本 | 24.22.3+（24.x）或 26.13.1+（随 DSH 0.4） |
| Go | 构建 MCP 检索服务二进制 | 1.25 |
| pnpm | DSH profile 插件依赖管理（由 dsh CLI 调用） | 随 DSH |

平台矩阵（make release 产物）：darwin/amd64、darwin/arm64、linux/amd64、linux/arm64、windows/amd64。

## 1. 构建（可选，但推荐发版前执行）

```bash
npm test                 # 技能资产与引用完整性检查
make -C mcp release      # 交叉编译 5 平台二进制到 mcp/dist/ + SHA256SUMS
# 只构建当前平台：npm run mcp:build（= make -C mcp binaries）
```

- 构建 flags 统一 -trimpath -ldflags "-s -w -buildid=" + CGO_ENABLED=0（纯静态）。
- **不提交** mcp/bin、mcp/dist（已入 .gitignore）；发版产物走 npm 包或 release 附件。

## 2. 打包 npm tarball

```bash
npm pack --pack-destination dist-pack
# 产物：dist-pack/dsh-plugin-patent-writing-<version>.tgz（约 61KB，源码模式）
```

package.json 的 files 已包含 mcp/launcher、mcp/patent-mcp.cordis.yml 与 Go 源码；若希望**随包分发预编译二进制**（离线安装），在 pack 前执行过 make -C mcp release 即可——files 同样包含 mcp/dist，包体会随之增大。

注意：`mcp/.gitignore` 的 `dist/` 规则会让 npm 打包时**静默排除** `mcp/dist`（即使 files 列了它），所以仓库另有 `mcp/.npmignore`（只忽略 `bin/`、`.gocache/`）让预编译二进制能进 tarball。没有随包二进制时，postinstall 只能回退到 GitHub release 下载或本地 Go ≥1.25 构建；本机 Go 1.21 无法构建。

## 3. 安装插件到 DSH profile

```bash
dsh plugin --profile web add file:/absolute/path/dist-pack/dsh-plugin-patent-writing-<version>.tgz
```

- <profile> 按实际环境替换（本机为 web）。命令内部用 pnpm 把 tarball 写入 <DSH_HOME>/profiles/<profile>/package.json 并安装到 node_modules/。
- tarball 必须放在双方可见的路径；/tmp 在部分沙箱环境不共享，放工作区目录最稳。

### 3.0 postinstall 供应链（v0.6.3+）

postinstall 按以下优先级自动准备当前平台的 MCP 二进制：

1. **随包分发**：npm 包内 `mcp/dist/` 已有当前平台二进制（pack 前跑过 `make release`）——直接使用；
2. **预编译下载**：从 GitHub release（`releases/download/v<版本>/`）下载 `go-patent-mcp-<os>-<arch>` 并按 `SHA256SUMS` 校验哈希（可用 `PATENT_MCP_DOWNLOAD_BASE` 指向自建镜像；`PATENT_MCP_SKIP_DOWNLOAD=1` 跳过）；
3. **源码构建**：本机 Go ≥1.25 直接 `go build`；
4. 全部失败：打印手动步骤（`PATENT_MCP_REQUIRE_BUILD=1` 时安装失败）。

诊断：`npm run mcp:doctor` 检查二进制/launcher/stdio 握手/工具注册。

### 3.1 ⚠️ pnpm 拦截 postinstall（已知行为）

pnpm ≥10 默认忽略依赖包的构建脚本，安装时会提示：

```
[ERR_PNPM_IGNORED_BUILDS] Ignored build scripts: dsh-plugin-patent-writing@file:...
```

后果：postinstall 不会自动构建 MCP 二进制。三种处理方式（任选其一）：

1. **profile 白名单**（推荐）：在 <DSH_HOME>/profiles/<profile>/pnpm-workspace.yaml 增加（键名随 pnpm 版本不同：pnpm ≥11 实测用 `allowBuilds`，旧版为 `onlyBuiltDependencies`）：

   ```yaml
   allowBuilds:
     dsh-plugin-patent-writing: true   # pnpm 11（本机实测）
   ```

   ```yaml
   onlyBuiltDependencies:
     - dsh-plugin-patent-writing       # pnpm 10
   ```

   然后重跑第 3 步的 dsh plugin add。
2. **手动构建当前平台二进制**（本机已验证）：

   ```bash
   PKG=<DSH_HOME>/profiles/<profile>/node_modules/dsh-plugin-patent-writing
   cd "$PKG/mcp" && go build -trimpath -ldflags="-s -w -buildid=" \
     -o dist/go-patent-mcp-<os>-<arch> ./cmd/patent-mcp
   ```

   launcher 会自动按 uname/平台选择该文件。
3. **随包分发**：pack 前 make -C mcp release，跳过构建直接使用包内 mcp/dist。

### 3.2 安装技能目录

```bash
node "<DSH_HOME>/profiles/<profile>/node_modules/dsh-plugin-patent-writing/scripts/install-skills.mjs"
node "<...>/scripts/install-skills.mjs --check"   # 校验
```

技能落到 <DSH_HOME>/skills（diagram-design、patent-disclosure）。安装后无需重启即可被新会话加载；已开启会话的技能目录按 DSH 热加载策略刷新。

## 4. 注册 MCP 检索服务（search_cn_patents / get_patent_detail）

```bash
cd "<DSH_HOME>/profiles/<profile>/node_modules/dsh-plugin-patent-writing"
node scripts/enable-mcp.mjs            # 渲染 overlay 到 ~/.dsh/patent-mcp.cordis.yml
```

两种启用方式：

- **单次**：dsh web --patch "$HOME/.dsh/patent-mcp.cordis.yml"（启动时挂载）；
- **持久**：把渲染出的 - insert: 块（id: patent-mcp，@deepseek-ai/dsh-mcp-client，transport: stdio，command 指向 launcher）合并进持久 patch 层——<DSH_HOME>/cordis.patch.yml（全部 profile）或 <DSH_HOME>/profiles/<profile>/cordis.patch.yml（单 profile），**追加而不是覆盖**已有行。

本机验证用过的持久化追加块：

```yaml
# go-patent MCP stdio server (dsh-plugin-patent-writing)
- insert:
    - id: patent-mcp
      name: "@deepseek-ai/dsh-mcp-client"
      config:
        serverName: patent
        transport: stdio
        command: <DSH_HOME>/profiles/<profile>/node_modules/dsh-plugin-patent-writing/mcp/launcher/go-patent-mcp
        args: []
        failOnStartupError: false
```

Windows 的 command 指向 mcp\launcher\go-patent-mcp.cmd（或直接指到 dist 的 .exe）。

## 5. 验证

1. **stdio 冒烟**（不依赖 DSH）：

   ```bash
   printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"s","version":"0"}}}\n' \
     | <plugin>/mcp/launcher/go-patent-mcp | head -c 200
   # 期望返回 "serverInfo":{"name":"go-patent-mcp",...}
   ```

2. **组合配置**：dsh --profile <profile> --dump-config | grep -A8 "patent-mcp" 能看到注册行。
3. **会话内**：新开会话后，工具列表出现 mcp__patent__search_cn_patents 与 mcp__patent__get_patent_detail；技能目录出现两阶段描述的 patent-disclosure。
4. **真实检索**（需可出网）：调用 search_cn_patents(title=容灾, abstract=Kubernetes)，检查响应含 parse_ok:true 与命中列表；blocked:true 表示通道被拦（配代理），不代表零命中。

## 6. 发版

```bash
# 版本号对齐 package.json version 后：
git add -A && git commit -m "release: v<version>"
git tag -a v<version> -m "v<version>: <摘要>"
git push origin dev --follow-tags
```

## 7. 升级已安装插件

```bash
dsh plugin --profile <profile> add file:<新 tgz>   # pnpm 覆盖安装
node "<pkg>/scripts/install-skills.mjs"            # 刷新技能
```

MCP 行无需改动（command 指向 launcher，路径不变）；若二进制有更新，重跑第 3.1 节的构建命令。profile patch 层含 patchReload: live 时补丁热生效，MCP 服务随新会话重连。
