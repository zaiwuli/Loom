# Loom 内置插件开发指南

Loom 采用**零额外内存开销的标准化内置插件架构**（Go `Plugin` 接口 + 前端组件注册表）。新增一个功能插件只需 **3 步**，**无需改动 `App.vue` 或 `server.go` 的业务代码**：

## 第 1 步：编写后端插件（1 个文件）
在 `internal/plugins/` 下新建文件（参考 `internal/plugins/media_server.go`），实现 `Plugin` 接口（如需监听事件总线或后台定时任务，可额外实现 `BackgroundPlugin`）：

```go
type Plugin interface {
    Meta() PluginMeta
    RegisterRoutes(mux *http.ServeMux, host Host)
    Status(ctx context.Context, host Host) Status
}
```

然后在 `internal/plugins/plugin.go` 的 `NewDefaultManager()` 中注册 1 行：
```go
m.Register(NewMyPlugin())
```

## 第 2 步：编写前端插件页面（1 个文件）
在 `web/src/plugins/` 下新建 `<MyPlugin>.vue`（参考 `web/src/plugins/MediaServerPlugin.vue`）：
- 可接收 props：`plugin`、`rules`、`gitPlanCfg`
- 可触发 emits：`open-picker`、`toast`、`saved`、`jump-workbench`
- 通过 `defineExpose({ save, saving })` 暴露保存方法，自动接入顶部 Hero「保存」按钮。

然后在 `web/src/plugins/registry.js` 中注册 1 行：
```js
export const PLUGIN_COMPONENTS = {
  media_server: MediaServerPlugin,
  my_plugin: MyPlugin
}
```

## 第 3 步：验证构建
```bash
go test ./...
cd web && npm run build
```
