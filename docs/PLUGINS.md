# Loom 内置插件开发指南（v2）

Loom 采用**零额外内存开销的标准化内置插件架构**（Go 插件目录 + 前端配置注册表）。v2 精简为 8 个核心能力模块：`cloud115`、`storage`、`unpack`、`passwords`、`bark_trigger`、`telegram`、`webhook`、`api`。

## 新增自定义设置面板（3 步）

### 第 1 步：注册后端元信息
在 `internal/plugins/registry.go` 中追加插件定义，并在 `internal/api/` 注册对应的配置路由。所有敏感字段（Token / Secret / Cookie / 密码）必须采用只写接口并在存储层使用 AES-256-GCM 加密。

### 第 2 步：编写前端组件（1 个文件）
在 `web/src/plugins/` 下新建 `<MyPlugin>.vue`：
- 接收 props：`plugin`
- 触发 emits：`open-picker`、`toast`、`saved`
- 通过 `defineExpose({ save, saving })` 暴露保存方法。

然后在 `web/src/plugins/registry.js` 中注册 1 行：
```js
export const PLUGIN_COMPONENTS = {
  my_plugin: MyPlugin
}
```

### 第 3 步：验证构建
```bash
go test ./...
cd web && npm run build
```
