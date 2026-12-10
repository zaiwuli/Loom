package plugins

type PluginMeta struct {
	ID       string `json:"id"`
	Category string `json:"category"` // storage | ingest | extract | notify
	Name     string `json:"name"`
	Desc     string `json:"desc"`
	Icon     string `json:"icon"`
	Color    string `json:"color"`
	Core     bool   `json:"core"`
	Ready    bool   `json:"ready"`
}

func Catalog() []PluginMeta {
	return []PluginMeta{
		{ID: "cloud115", Category: "storage", Name: "115 网盘连接", Desc: "配置 115 Cookie、云根目录及风控状态", Icon: "cloud", Color: "blue", Core: true, Ready: true},
		{ID: "storage", Category: "storage", Name: "目录与路径中心", Desc: "一页配齐 115 默认目录、NAS 本地挂载体检与云端/本地自动监控目录", Icon: "folder", Color: "indigo", Core: true, Ready: true},
		{ID: "unpack", Category: "extract", Name: "解压策略", Desc: "配置解压输出目录、按日期建夹、单层去包裹、原包处置与离线自动接力", Icon: "box", Color: "indigo", Core: true, Ready: true},
		{ID: "passwords", Category: "extract", Name: "压缩包密码本", Desc: "维护加密保存的自动解压密码候选库（只写不读）", Icon: "key", Color: "orange", Core: false, Ready: true},
		{ID: "bark_trigger", Category: "ingest", Name: "Bark 联动触发解压", Desc: "接收 Bark 通知并按 90 秒合并窗口定向扫描自动解压，支持透传转发", Icon: "bell", Color: "amber", Core: false, Ready: true},
		{ID: "sorter_link", Category: "notify", Name: "联动整理工具 (Loom Sorter)", Desc: "输入整理工具地址一键双向配对，解压完成实时通知整理并支持任务直达", Icon: "link", Color: "blue", Core: false, Ready: true},
		{ID: "telegram", Category: "notify", Name: "Telegram 机器人通知", Desc: "任务完成与异常推送及离线/解压快捷指令交互", Icon: "send", Color: "sky", Core: false, Ready: true},
		{ID: "webhook", Category: "notify", Name: "Webhook 通用回调", Desc: "Bark / 企微 / 飞书 / 自定义 HTTP 通知", Icon: "webhook", Color: "slate", Core: false, Ready: true},
		{ID: "api", Category: "notify", Name: "API 令牌与外部接入", Desc: "管理外部脚本与快捷指令的 API 访问令牌", Icon: "lock", Color: "steel", Core: false, Ready: true},
	}
}
