# epub.cnipa.gov.cn 直连 MCP 可行性报告

状态：探索完成（2026-12-22，本机 Ubuntu WSL + DSH Web 环境，全部实测）。结论：**纯 headless 浏览器直连不可行；可行路线是「真实 headed Chrome + 本地 TLS 终结代理」的 k8sdr 架构移植，但维护成本高**。当前推荐维持「Google Patents MCP 初筛 + 人工 epub 复核」纪律。

## 实测证据

| 探测 | 结果 |
| --- | --- |
| DNS / TCP:80 / HTTP | 可达；GET / 返回瑞数 WAF 202 挑战页（meta id `K5MK4FPPNWrv`，2.7KB 混淆壳） |
| TCP:443 / HTTPS | 超时（黑洞），chrome 必须走 http:80 |
| 202 → 挑战 JS | 浏览器内自动加载 `/z5gPWiiwO6ht/2h9AIDg9eZgY.b4c45da.js`，设置 3 个 cookie（`NOh8RTWx6K2dS`、`WEB=20111132`、`NOh8RTWx6K2dT`）后自动重载 |
| 带 cookie 重载 | **400（6B 空体）**，卡死循环 |
| headless 变体 | plain / `--disable-blink-features=AutomationControlled` / `--headless=old` / chrome-headless-shell **全部同样 400** |
| route 拦截剥 `Upgrade-Insecure-Requests` + `sec-*` | 仍 400 |
| cookie 重放到 curl / 页内 fetch | 400（WAF 校验的不仅是 cookie，还有浏览器指纹） |

对照：k8sdr 项目曾用「**真实 headed** Chrome + 本地 TLS 终结代理（自签证书 + `--host-resolver-rules` 指向 127.0.0.1 + 剥 sec-* 头）」走通同一挑战流拿到 200 真页——差别在 headed 与 headless 的浏览器指纹，瑞数 WAF 能识别 headless 环境。

## 可行路线与成本


- `poc.mjs`：TLS 代理 + HTTP 代理两种模式（本沙箱禁 chrome 连 127.0.0.1 高端口，HTTP 代理模式可用）
- `probe.mjs`：挑战流逐请求观测（202→JS→cookie→400 循环的证据链）
- `variants.mjs`：四种 headless 变体对比（全部 400）
- `replay.mjs`：cookie 重放与页内 fetch（均 400）
