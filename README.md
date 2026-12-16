# Loom

面向 NAS 的轻量级 115 云端离线下载与三层混合解压控制台（v2 专注解压版）。

> 目录分类、重命名、合集整理、去重与回滚功能已独立拆分至伴生项目 `loom-sorter`。Loom 通过标准 `loom.handoff/v1` 交接协议将解压产物单向移交下游。

## 核心特性

- **单二进制、单端口（`:5656`）**：Go 后端 + 构建期静态编译的 Vue 3 + Tailwind 前端（`//go:embed` 内嵌），运行期零 Node.js / Python 依赖，低内存常驻。
- **单 SQLite WAL 读写分离**：写连接串行防锁死，读连接并发响应 Web UI。
- **115 优先级网关与防风控**：前后台请求分级调度（`P0 > P1 > P2`），内置预算配额（默认 `400/h`、`2800/day`）、限流、熔断与退避保护。
- **三层混合解压**：115 云端解压为主、HTTP Range 远程读 ZIP 目录预检为辅、本地 `7zz` 兜底处理分卷与超大包。
- **安全凭据加密**：115 Cookie、Telegram Bot Token、Webhook Secret 采用 AES-256-GCM 静态加密且只写不读；压缩包密码本加密落盘，支持界面明文查看与随时追加管理。
- **标准交接协议（`loom.handoff/v1`）**：每次解压完成后原子写入交接清单，并提供只读状态接口供独立整理工具安全接管。

## 快速开始

```bash
docker compose up -d
```

打开浏览器访问 `http://<NAS-IP>:5656`。

## 架构文档

- 架构与解压规则：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)
- 插件扩展指南：[docs/PLUGINS.md](docs/PLUGINS.md)
