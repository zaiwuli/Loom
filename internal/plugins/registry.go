package plugins

type PluginMeta struct {
	ID       string `json:"id"`
	Category string `json:"category"` // storage | ingest | extract | archive | notify
	Name     string `json:"name"`
	Desc     string `json:"desc"`
	Icon     string `json:"icon"`
	Color    string `json:"color"`
	Core     bool   `json:"core"`
	Ready    bool   `json:"ready"`
}

func Catalog() []PluginMeta {
	return []PluginMeta{
		{ID: "cloud115", Category: "storage", Name: "115 网盘连接", Desc: "配置 115 Cookie、云根目录及生活事件监测", Icon: "cloud", Color: "blue", Core: true, Ready: true},
		{ID: "storage", Category: "storage", Name: "目录与路径中心", Desc: "一页配齐 115 默认目录、NAS 本地挂载体检与云端/本地自动监控目录", Icon: "folder", Color: "indigo", Core: true, Ready: true},
		{ID: "unpack", Category: "extract", Name: "解压策略", Desc: "配置解压输出目录、按日期建夹、原包处理与失败回退", Icon: "box", Color: "indigo", Core: true, Ready: true},
		{ID: "passwords", Category: "extract", Name: "压缩包密码本", Desc: "维护加密保存的自动解压密码候选库", Icon: "key", Color: "orange", Core: false, Ready: true},
		{ID: "categories", Category: "archive", Name: "分类与归档规则", Desc: "配置分类关键词、目标目录与写真套包整夹/拆分策略", Icon: "layers", Color: "blue", Core: true, Ready: true},
		{ID: "naming", Category: "archive", Name: "命名清洗词库", Desc: "维护冗余前缀与水印清理词库", Icon: "edit", Color: "purple", Core: true, Ready: true},
		{ID: "regex_rules", Category: "archive", Name: "正则清洗规则", Desc: "编辑、停用或删除默认正则并实时试跑", Icon: "code", Color: "indigo", Core: false, Ready: true},
		{ID: "ocr", Category: "archive", Name: "OCR 分类识别", Desc: "按需连接独立 loom-ocr 容器辅助封面与无意义命名归类", Icon: "scan", Color: "violet", Core: false, Ready: true},
		{ID: "bark_trigger", Category: "ingest", Name: "Bark 联动触发解压", Desc: "接收 Bark 通知并按 90 秒合并窗口自动扫描解压，支持透传转发", Icon: "bell", Color: "amber", Core: false, Ready: true},
		{ID: "year_rules", Category: "archive", Name: "年份与日期规则", Desc: "旧资源年份阈值、日期格式与目录定年", Icon: "calendar", Color: "teal", Core: false, Ready: true},
		{ID: "junk", Category: "archive", Name: "广告过滤与查重", Desc: "小视频阈值、广告词与 SHA1 查重策略", Icon: "shield", Color: "rose", Core: false, Ready: true},
		{ID: "media_exts", Category: "archive", Name: "媒体文件类型", Desc: "自定义音视频、图片与压缩包扩展名", Icon: "film", Color: "sky", Core: false, Ready: true},
		{ID: "schedules", Category: "archive", Name: "定时自动归档", Desc: "可视化定时计划扫描与自动安全执行", Icon: "clock", Color: "teal", Core: false, Ready: true},
		{ID: "folding", Category: "archive", Name: "日期目录自动折叠", Desc: "定期将解压输出的旧日期壳折叠进历史归档", Icon: "archive", Color: "amber", Core: false, Ready: true},
		{ID: "ai", Category: "archive", Name: "AI 辅助整理", Desc: "提示词采样与 JSON 方案批量导入", Icon: "sparkles", Color: "pink", Core: false, Ready: true},
		{ID: "undo_history", Category: "archive", Name: "整理撤回记录", Desc: "查看近期整理与改名批次，支持一键原样还原", Icon: "undo", Color: "amber", Core: false, Ready: true},
		{ID: "telegram", Category: "notify", Name: "Telegram 机器人通知", Desc: "任务完成与异常推送及机器人交互", Icon: "send", Color: "sky", Core: false, Ready: true},
		{ID: "webhook", Category: "notify", Name: "Webhook 通用回调", Desc: "Bark / 企微 / 自定义 HTTP 通知", Icon: "webhook", Color: "slate", Core: false, Ready: true},
		{ID: "api", Category: "notify", Name: "API 令牌与外部接入", Desc: "管理外部脚本与快捷指令访问令牌", Icon: "lock", Color: "steel", Core: false, Ready: true},
	}
}
