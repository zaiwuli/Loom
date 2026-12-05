package extract

import (
	"path/filepath"
	"strings"
)

const (
	// Cloud115MaxArchiveBytes is 115 VIP's official 20GB cloud-extraction limit.
	Cloud115MaxArchiveBytes int64 = 20 * 1024 * 1024 * 1024
	// Cloud115MaxPasswordTries caps cloud password attempts to avoid WAF rate-limits.
	Cloud115MaxPasswordTries = 3
)

type RouteKind string

const (
	RouteCloud115          RouteKind = "cloud_115"
	RouteZipRangePeek      RouteKind = "zip_range_peek"
	RouteLocal7zz          RouteKind = "local_7zz"
	RouteSkipMissingVolume RouteKind = "skip_missing_volume"
)

type RouteInput struct {
	Filename            string
	SizeBytes           int64
	IsSplitVolume       bool
	MissingVolumeReason string
	KnownNonUTF8        bool
	IsEncrypted         bool
	PasswordCandidates  int
	HasDirectURL        bool
	ZipAlreadyPeeked    bool
}

type RouteDecision struct {
	Route  RouteKind `json:"route"`
	Reason string    `json:"reason"`
}

// DecideRoute selects the safest and cheapest extraction tier for a 115 cloud archive.
func DecideRoute(in RouteInput) RouteDecision {
	if in.MissingVolumeReason != "" {
		return RouteDecision{
			Route:  RouteSkipMissingVolume,
			Reason: "分卷不完整，已熔断跳过：" + in.MissingVolumeReason,
		}
	}

	isSplit := in.IsSplitVolume || partRarRe.MatchString(filepath.Base(in.Filename)) || numericRe.MatchString(filepath.Base(in.Filename))
	ext := strings.ToLower(filepath.Ext(in.Filename))
	cloudSupportedExt := ext == ".zip" || ext == ".rar" || ext == ".7z"

	if isSplit {
		return RouteDecision{Route: RouteLocal7zz, Reason: "分卷压缩包不支持 115 云解压，转本地 7zzs"}
	}
	if !cloudSupportedExt {
		return RouteDecision{Route: RouteLocal7zz, Reason: "非 zip/rar/7z 格式或伪装后缀，转本地 7zzs"}
	}
	if in.SizeBytes > Cloud115MaxArchiveBytes {
		return RouteDecision{Route: RouteLocal7zz, Reason: "体积超过 115 云解压 20GB 上限，转本地 7zzs"}
	}
	if in.KnownNonUTF8 {
		return RouteDecision{Route: RouteLocal7zz, Reason: "检测到非 UTF-8 编码文件名，转本地 7zzs 防乱码"}
	}
	// Peek remote ZIP central directory BEFORE checking password book size so unencrypted ZIPs aren't forced local.
	if ext == ".zip" && in.HasDirectURL && !in.ZipAlreadyPeeked {
		return RouteDecision{Route: RouteZipRangePeek, Reason: "先通过 HTTP Range 远程读 ZIP 目录预检编码与加密状态"}
	}
	if in.PasswordCandidates > Cloud115MaxPasswordTries && (in.IsEncrypted || !in.ZipAlreadyPeeked) {
		return RouteDecision{Route: RouteLocal7zz, Reason: "候选密码超过 3 个，转本地 7zzs 跑密码本以防触发 115 风控"}
	}
	return RouteDecision{Route: RouteCloud115, Reason: "满足 115 云解压条件，零流量云端解压"}
}
