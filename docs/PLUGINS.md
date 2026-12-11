# Loom 内置插件开发指南（v2）

Loom 采用**零额外内存开销的内置能力模块架构**（Go 模块目录 + 前端设置表单）。v2 包含 9 个核心能力模块：`cloud115`、`storage`、`unpack`、`passwords`、`bark_trigger`、`sorter_link`、`telegram`、`webhook`、`api`。

## 新增自定义设置面板（3 步）

### 第 1 步：注册后端元信息
在 `internal/plugins/registry.go` 中追加插件定义，并在 `internal/api/` 注册对应的配置路由。所有敏感字段（Token / Secret / Cookie / 密码）必须采用只写接口并在存储层使用 AES-256-GCM 加密。

### 第 2 步：接入前端设置表单
在 `web/src/components/PluginFormsExtra.vue`（或 `PluginHubView.vue`）中新增该模块对应的设置表单区块即可。

### 第 3 步：验证构建
```bash
go test ./...
cd web && npm run build
```
