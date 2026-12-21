# Loom 架构与解压规则设计（v2）

Loom 是面向 NAS 的轻量级 115 云端离线下载与三层混合解压系统，采用 **Go 单二进制 + 嵌入式 Vue 3 静态前端 + 单 SQLite（WAL 读写分离）** 架构。所有目录分类、命名、整理、回滚与 OCR 识别职责均已解耦并移交独立仓库 `loom-sorter`。

## 1. 系统总览与设计原则

- **单进程单端口**：后端编译为单个静态 Go 二进制（默认监听 `:5656`），Vue 3 前端在构建阶段静态编译并通过 `//go:embed` 嵌入二进制，NAS 运行期零 Node.js、零 Python 依赖。
- **高内聚包边界**：保留 `config`、`events`、`storage`、`p115`、`links`、`extract`、`worker`、`plugins`、`api` 包，单向依赖，严禁混入目录分类与整理逻辑。
- **数据层读写分离**：单个 SQLite 文件开启 `WAL` 模式，写连接池固定 `MaxOpenConns(1)` 防锁冲突，读连接池独立并发；凭据经 AES-256-GCM 加密。
- **平滑迁移**：从 v1 升级首次启动时自动将历史整理配置脱敏导出至 `<data_dir>/migration/legacy-organize-export-<UTC>.json`，随后清理冗余配置键。

## 2. 115 优先级网关与风控策略

所有 115 API 调用统一经过 `internal/p115/gateway.go` 调度，且强制直连（不走外部代理）：

- **三级优先级队列**：
  - `P0`（交互优先）：Web UI 目录浏览、健康检查、用户主动点击操作。
  - `P1`（当前任务）：正在执行的离线轮询、云端解压状态查询、单次移动。
  - `P2`（后台低优）：浅层候选包扫描。
- **防风控护栏**：
  - 默认配额：`400/h`、`2800/day`（通过 `LOOM_P115_HOURLY_LIMIT` / `LOOM_P115_DAILY_LIMIT` 可调）。伴生工具 loom-sorter 的全部 115 操作也经 `/api/v1/link/p115/*` 接口进入同一网关与配额计数，不再单独切分预算。
  - 捕获 `405` / `403` / 频控响应时进入熔断与指数退避，状态通过 `/api/v1/handoff/status` 实时暴露给下游工具协同停机。

## 3. 三层混合解压策略

1. **第一层：115 云端解压（零流量、零本地磁盘）**
   - 适用：单文件 `.zip`/`.rar`/`.7z`、`≤ 20GB`、非分卷、无密码或已知密码（最多尝试 3 次）。
   - 全局云解压单并发排队，状态轮询阶梯退避（`5s → 10s → 20s → 30s`）。
2. **第二层：HTTP Range 远程直读预检（`internal/extract/zip_range.go`）**
   - 利用 115 下载直链的 `Range` 能力仅拉取 `.zip` 中央目录区，零整包下载即可预检加密状态、文件清单与编码。
3. **第三层：本地 `7zz` 兜底**
   - 适用：`> 20GB`、分卷包（`.part1.rar`/`.7z.001`/`.z01`）、伪装后缀（Magic Bytes 识别）、多密码尝试或 GBK/Shift-JIS 文件名纠正。
   - 严格路径安全校验（防 Zip Slip / 符号链接逃逸）、去重保护与分卷完整性前置校验。

## 4. 交接协议（`loom.handoff/v1`）

每次云端或本地解压成功后，Loom 原子写入 `loom.handoff/v1` 清单文件（`<work>/.loom-handoff/<ulid>.json`）并提供只读 API：

- `GET /api/v1/handoff/manifests?after=<id>&limit=50`
- `GET /api/v1/handoff/manifests/{manifest_id}`
- `GET /api/v1/handoff/status`（暴露 115 熔断状态、活跃离线目录 CID 锁集合、预算余额与解压队列数）

## 5. 通知、日期目录与故障中文显示

- **离线日期目录**：离线提交时可在目标目录下按当天日期自动创建 `YYYY-MM-DD` 子目录；解压输出同样支持按日期建子目录。通知中会带上 `日期目录` 字段。
- **Telegram 通知与菜单**：推送通知经 `formatTelegramHTML` 渲染为结构化 HTML 卡片（标题与正文空行分隔、字段标签带语义 emoji、动态内容转义并截断至 4096 字符以内）；`telegramBotCommands` 同步 11 条带 emoji 的 `/` 菜单，`/start`、`/menu` 提供快捷按钮面板，普通指令回复保持纯文本。Webhook 接收端使用 `plainNotifyText` 输出干净纯文本。
- **故障中文显示**：后端 `p115.HumanizeError` / `api.humanizeError` 将 115 错误码、上下文取消/超时、文件系统错误等转换为中文说明，原始代码保留为括号补充；前端 `friendlyDetail` / `apiErrorMessage` 对残留英文错误做兜底翻译。内部枚举与 JSON 契约不变，仅显示层翻译。
