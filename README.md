# Loom

面向 NAS 的轻量级 115 云端下载、解压与媒体整理一体化控制台。

## 核心特性

- **单二进制、单端口（`:5656`）**：Go 后端 + 构建期静态编译的 Vue 3 + Tailwind 前端（`//go:embed` 内嵌），运行期零 Node.js / Python 依赖，低内存常驻。
- **单 SQLite WAL 读写分离**：写连接串行防锁死，读连接并发响应 Web UI。
- **115 优先级网关与防风控**：前后台请求分级调度（`P0 > P1 > P2`），内置限流与退避保护。
- **三层混合解压**：115 云端解压为主、HTTP Range 远程读 ZIP 目录预检为辅、本地 `7zz` 兜底处理分卷与超大包。
- **可选独立 OCR 镜像**：OCR 作为独立容器按需启停（Docker Compose `profiles: ["ocr"]`），平时零内存占用。

## 快速开始

### 仅启动 Loom 主服务（推荐日常使用）

```bash
docker compose up -d
```

打开浏览器访问 `http://<NAS-IP>:5656`。

### 按需启用独立 OCR 容器

```bash
docker compose --profile ocr up -d
```

在 Loom「插件中心 → OCR 图片识别」中将服务地址设为 `http://loom-ocr:8080` 即可联动；识别完成后可随时停止释放内存：

```bash
docker compose stop loom-ocr
```

## 架构文档

详见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。
