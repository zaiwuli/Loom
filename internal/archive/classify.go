package archive

import (
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type BundleKind string

const (
	BundleSingleVideo BundleKind = "single_video"
	BundleMultiVideo  BundleKind = "multi_video"
	BundleOpticalDisc BundleKind = "optical_disc" // BDMV / VIDEO_TS
	BundleGallery     BundleKind = "gallery"      // Pure image set
	BundlePhotoSet    BundleKind = "photo_set"    // Mixed photos + videos (写真套包)
	BundleArchive     BundleKind = "archive"      // Contains compressed packages
	BundleMixed       BundleKind = "mixed"
)

type BundleEntry struct {
	RelPath string // slash-separated relative path inside the bundle root
	Size    int64
	IsDir   bool
}

type ClassifyOptions struct {
	// SplitPhotoSet splits mixed photo+video sets into separate media items instead of atomic protection.
	// Defaults to false (keep photo+video sets together atomically).
	SplitPhotoSet bool
}

type SidecarBinding struct {
	VideoPath string   `json:"video_path"`
	Sidecars  []string `json:"sidecars"`
}

type BundlePlan struct {
	Kind       BundleKind       `json:"kind"`
	Atomic     bool             `json:"atomic"`
	VideoCount int              `json:"video_count"`
	ImageCount int              `json:"image_count"`
	Reason     string           `json:"reason"`
	Sidecars   []SidecarBinding `json:"sidecars,omitempty"`
}

var (
	videoExts   = map[string]bool{".mp4": true, ".mkv": true, ".mov": true, ".avi": true, ".wmv": true, ".ts": true, ".m2ts": true, ".flv": true, ".webm": true, ".rmvb": true}
	imageExts   = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true, ".bmp": true, ".heic": true, ".avif": true}
	sidecarExts = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sup": true, ".sub": true, ".nfo": true}
	archiveExts = map[string]bool{".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".iso": true}
	splitVolRe  = regexp.MustCompile(`(?i)(?:\.(?:7z|zip|rar|tar)\.\d{3}|\.part\d+\.rar|\.r\d{2}|\.z\d{2})$`)
)

func isArchiveFilename(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if archiveExts[ext] {
		return true
	}
	return splitVolRe.MatchString(name)
}

// ClassifyBundle inspects a directory's entries and determines whether it must be archived atomically
// (optical discs, pure galleries, mixed photo+video sets) or processed per-video with sidecar bindings.
func ClassifyBundle(entries []BundleEntry, opts ClassifyOptions) BundlePlan {
	var videos []string
	var sidecars []string
	imageCount := 0
	archiveCount := 0

	for _, e := range entries {
		norm := strings.Trim(strings.ReplaceAll(e.RelPath, "\\", "/"), "/")
		if norm == "" {
			continue
		}
		// Optical disc markers must appear as directory segments (not plain filenames).
		parts := strings.Split(strings.ToUpper(norm), "/")
		dirParts := parts
		if !e.IsDir && len(parts) > 0 {
			dirParts = parts[:len(parts)-1]
		}
		for _, seg := range dirParts {
			if seg == "BDMV" || seg == "VIDEO_TS" {
				return BundlePlan{
					Kind:   BundleOpticalDisc,
					Atomic: true,
					Reason: "检测到蓝光/DVD 原盘结构（BDMV/VIDEO_TS），整目录原子保护",
				}
			}
		}
		if e.IsDir {
			continue
		}
		if isArchiveFilename(norm) {
			archiveCount++
			continue
		}
		ext := strings.ToLower(filepath.Ext(norm))
		switch {
		case videoExts[ext]:
			videos = append(videos, norm)
		case imageExts[ext]:
			imageCount++
		case sidecarExts[ext]:
			sidecars = append(sidecars, norm)
		}
	}

	// Any archive present (even alongside cover.jpg or sample.mp4) must go through extraction first.
	if archiveCount > 0 {
		return BundlePlan{
			Kind:       BundleArchive,
			Atomic:     false,
			VideoCount: len(videos),
			ImageCount: imageCount,
			Reason:     "包含压缩包或分卷包，需先进入解压流程后再二次分类",
		}
	}

	if imageCount > 0 && len(videos) == 0 {
		return BundlePlan{
			Kind:       BundleGallery,
			Atomic:     true,
			ImageCount: imageCount,
			Reason:     "纯图集目录，整夹原子归档",
		}
	}

	if imageCount >= 5 && len(videos) > 0 {
		if !opts.SplitPhotoSet {
			return BundlePlan{
				Kind:       BundlePhotoSet,
				Atomic:     true,
				VideoCount: len(videos),
				ImageCount: imageCount,
				Reason:     "检测到写真套包（图片与配套视频共存），默认整包原子归档保留上下文",
			}
		}
		return BundlePlan{
			Kind:       BundlePhotoSet,
			Atomic:     false,
			VideoCount: len(videos),
			ImageCount: imageCount,
			Reason:     "写真套包已开启拆分模式，图片与视频将按规则分别归档",
			Sidecars:   bindSidecars(videos, sidecars),
		}
	}

	bindings := bindSidecars(videos, sidecars)
	if len(videos) == 1 {
		return BundlePlan{
			Kind:       BundleSingleVideo,
			Atomic:     false,
			VideoCount: 1,
			ImageCount: imageCount,
			Reason:     "单视频资源，连同伴生字幕/封面同步归档",
			Sidecars:   bindings,
		}
	}
	if len(videos) > 1 {
		return BundlePlan{
			Kind:       BundleMultiVideo,
			Atomic:     false,
			VideoCount: len(videos),
			ImageCount: imageCount,
			Reason:     "多视频合集，逐个绑定伴生字幕后归档",
			Sidecars:   bindings,
		}
	}

	return BundlePlan{
		Kind:   BundleMixed,
		Atomic: true,
		Reason: "未识别为标准音视频或图集，保守按整目录保留",
	}
}

func bindSidecars(videos, sidecars []string) []SidecarBinding {
	if len(videos) == 0 || len(sidecars) == 0 {
		return nil
	}
	type vInfo struct {
		path string
		dir  string
		base string
	}
	vList := make([]vInfo, 0, len(videos))
	for _, v := range videos {
		vList = append(vList, vInfo{
			path: v,
			dir:  path.Dir(v),
			base: strings.ToLower(strings.TrimSuffix(path.Base(v), filepath.Ext(v))),
		})
	}
	// Match longest stem first so "movie.part2.srt" binds uniquely to "movie.part2.mp4" instead of "movie.mp4".
	sort.SliceStable(vList, func(i, j int) bool {
		return len(vList[i].base) > len(vList[j].base)
	})

	byVideo := make(map[string][]string, len(videos))
	for _, sc := range sidecars {
		scDir := path.Dir(sc)
		scBase := strings.ToLower(strings.TrimSuffix(path.Base(sc), filepath.Ext(sc)))
		for _, v := range vList {
			if v.dir != scDir {
				continue
			}
			if scBase == v.base ||
				strings.HasPrefix(scBase, v.base+".") ||
				strings.HasPrefix(scBase, v.base+"_") ||
				strings.HasPrefix(scBase, v.base+"-") {
				byVideo[v.path] = append(byVideo[v.path], sc)
				break
			}
		}
	}

	out := make([]SidecarBinding, 0, len(byVideo))
	for _, v := range videos {
		if list := byVideo[v]; len(list) > 0 {
			out = append(out, SidecarBinding{VideoPath: v, Sidecars: list})
		}
	}
	return out
}
