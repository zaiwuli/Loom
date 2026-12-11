package extract

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	partRarRe  = regexp.MustCompile(`(?i)^(.+?)\.part(\d+)\.rar$`)
	numericRe  = regexp.MustCompile(`(?i)^(.+?\.(?:7z|zip|rar|tar))\.(\d{3})$`)
	oldRarRe   = regexp.MustCompile(`(?i)^(.+?)\.r(\d{2})$`)
	zipSplitRe = regexp.MustCompile(`(?i)^(.+?)\.z(\d{2})$`)
)

type VolumeStatus struct {
	IsArchive     bool
	IsPrimary     bool
	Complete      bool
	MissingReason string
	Members       []string
}

func IsArchiveExt(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".zip", ".rar", ".7z", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".iso"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return numericRe.MatchString(name) || oldRarRe.MatchString(name) || zipSplitRe.MatchString(name)
}

// IsPrimaryArchiveName reports whether a filename (e.g., on 115 cloud) is an archive primary entry
// and not a secondary split-volume part (.part2.rar, .002, .r01, .z01).
func IsPrimaryArchiveName(name string) bool {
	base := filepath.Base(name)
	if m := partRarRe.FindStringSubmatch(base); len(m) == 3 {
		num, _ := strconv.Atoi(m[2])
		return num == 1
	}
	if m := numericRe.FindStringSubmatch(base); len(m) == 3 {
		num, _ := strconv.Atoi(m[2])
		return num == 1
	}
	if oldRarRe.MatchString(base) || zipSplitRe.MatchString(base) {
		return false
	}
	return IsArchiveExt(base)
}

// InspectVolume checks whether filePath is an archive, whether it is the primary volume,
// and whether all companion split-volume parts are present on disk.
func InspectVolume(filePath string) VolumeStatus {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)

	// Case 1: foo.part01.rar / foo.part1.rar
	if m := partRarRe.FindStringSubmatch(base); len(m) == 3 {
		prefix := m[1]
		num, _ := strconv.Atoi(m[2])
		if num != 1 {
			return VolumeStatus{IsArchive: true, IsPrimary: false}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return VolumeStatus{IsArchive: true, IsPrimary: true, Complete: false, MissingReason: "READ_DIR_FAILED"}
		}
		foundNums := make(map[int]string)
		maxNum := 1
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if sm := partRarRe.FindStringSubmatch(e.Name()); len(sm) == 3 && strings.EqualFold(sm[1], prefix) {
				n, _ := strconv.Atoi(sm[2])
				if n > 0 {
					foundNums[n] = filepath.Join(dir, e.Name())
					if n > maxNum {
						maxNum = n
					}
				}
			}
		}
		if maxNum < 2 {
			return VolumeStatus{
				IsArchive: true, IsPrimary: true, Complete: false,
				MissingReason: "MISSING_VOLUME_PART_2",
			}
		}
		var members []string
		for i := 1; i <= maxNum; i++ {
			p, ok := foundNums[i]
			if !ok {
				return VolumeStatus{
					IsArchive: true, IsPrimary: true, Complete: false,
					MissingReason: fmt.Sprintf("MISSING_VOLUME_PART_%d", i),
				}
			}
			members = append(members, p)
		}
		return VolumeStatus{IsArchive: true, IsPrimary: true, Complete: true, Members: members}
	}

	// Case 2: foo.7z.001 / foo.zip.001
	if m := numericRe.FindStringSubmatch(base); len(m) == 3 {
		prefix := m[1]
		num, _ := strconv.Atoi(m[2])
		if num != 1 {
			return VolumeStatus{IsArchive: true, IsPrimary: false}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return VolumeStatus{IsArchive: true, IsPrimary: true, Complete: false, MissingReason: "READ_DIR_FAILED"}
		}
		foundNums := make(map[int]string)
		maxNum := 1
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if sm := numericRe.FindStringSubmatch(e.Name()); len(sm) == 3 && strings.EqualFold(sm[1], prefix) {
				n, _ := strconv.Atoi(sm[2])
				if n > 0 {
					foundNums[n] = filepath.Join(dir, e.Name())
					if n > maxNum {
						maxNum = n
					}
				}
			}
		}
		if maxNum < 2 {
			return VolumeStatus{
				IsArchive: true, IsPrimary: true, Complete: false,
				MissingReason: "MISSING_VOLUME_002",
			}
		}
		var members []string
		for i := 1; i <= maxNum; i++ {
			p, ok := foundNums[i]
			if !ok {
				return VolumeStatus{
					IsArchive: true, IsPrimary: true, Complete: false,
					MissingReason: fmt.Sprintf("MISSING_VOLUME_%03d", i),
				}
			}
			members = append(members, p)
		}
		return VolumeStatus{IsArchive: true, IsPrimary: true, Complete: true, Members: members}
	}

	// Case 3: secondary old-style split volumes (.r00, .z01) are never primary
	if oldRarRe.MatchString(base) || zipSplitRe.MatchString(base) {
		return VolumeStatus{IsArchive: true, IsPrimary: false}
	}

	if !IsArchiveExt(base) {
		return VolumeStatus{IsArchive: false}
	}
	lowBase := strings.ToLower(base)
	if strings.HasSuffix(lowBase, ".rar") || strings.HasSuffix(lowBase, ".zip") {
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		isZip := strings.HasSuffix(lowBase, ".zip")
		if entries, err := os.ReadDir(dir); err == nil {
			companions := make(map[int]string)
			maxIdx := -1
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				en := e.Name()
				if isZip {
					if m := zipSplitRe.FindStringSubmatch(en); len(m) == 3 && strings.EqualFold(m[1], stem) {
						n, _ := strconv.Atoi(m[2])
						companions[n] = filepath.Join(dir, en)
						if n > maxIdx {
							maxIdx = n
						}
					}
				} else {
					if m := oldRarRe.FindStringSubmatch(en); len(m) == 3 && strings.EqualFold(m[1], stem) {
						n, _ := strconv.Atoi(m[2])
						companions[n] = filepath.Join(dir, en)
						if n > maxIdx {
							maxIdx = n
						}
					}
				}
			}
			if maxIdx >= 0 {
				start := 0
				if isZip {
					start = 1
				}
				members := []string{filePath}
				for i := start; i <= maxIdx; i++ {
					p, ok := companions[i]
					if !ok {
						return VolumeStatus{
							IsArchive: true, IsPrimary: true, Complete: false,
							MissingReason: fmt.Sprintf("MISSING_VOLUME_%02d", i),
						}
					}
					members = append(members, p)
				}
				return VolumeStatus{IsArchive: true, IsPrimary: true, Complete: true, Members: members}
			}
		}
	}
	return VolumeStatus{IsArchive: true, IsPrimary: true, Complete: true, Members: []string{filePath}}
}

var (
	cloudPartRarRe = regexp.MustCompile(`(?i)^(.*)\.part(\d+)\.rar$`)
	cloudNumVolRe  = regexp.MustCompile(`(?i)^(.*)\.(\d{3})$`)
	cloudTailVolRe = regexp.MustCompile(`(?i)^(.*)\.(z\d{2}|r\d{2})$`)
)

// InspectCloudVolumeSiblings inspects sibling filenames in the same cloud folder for split-volume
// membership, primary-part validation, and missing-part warnings.
func InspectCloudVolumeSiblings(name string, siblings []string) (isSplit bool, memberCount int, warnMsg string) {
	if cloudTailVolRe.MatchString(name) {
		return true, 1, "此为分卷非首卷（请对主卷触发解压）"
	}
	if m := cloudPartRarRe.FindStringSubmatch(name); len(m) == 3 {
		base := strings.ToLower(m[1])
		partNum, _ := strconv.Atoi(m[2])
		if partNum > 1 {
			return true, 1, "此为分卷非首卷（请对 .part1.rar 触发解压）"
		}
		parts := map[int]bool{}
		maxPart := 1
		for _, s := range siblings {
			if sm := cloudPartRarRe.FindStringSubmatch(s); len(sm) == 3 && strings.ToLower(sm[1]) == base {
				n, _ := strconv.Atoi(sm[2])
				if n > 0 {
					parts[n] = true
					if n > maxPart {
						maxPart = n
					}
				}
			}
		}
		cnt := len(parts)
		if cnt == 0 {
			cnt = 1
		}
		for i := 1; i <= maxPart; i++ {
			if !parts[i] {
				return true, cnt, fmt.Sprintf("分卷不完整：缺少 .part%d.rar（共检测到 %d 卷）", i, len(parts))
			}
		}
		return true, cnt, ""
	}
	if m := cloudNumVolRe.FindStringSubmatch(name); len(m) == 3 {
		base := strings.ToLower(m[1])
		partNum, _ := strconv.Atoi(m[2])
		if partNum > 1 {
			return true, 1, "此为分卷非首卷（请对 .001 触发解压）"
		}
		parts := map[int]bool{}
		maxPart := 1
		for _, s := range siblings {
			if sm := cloudNumVolRe.FindStringSubmatch(s); len(sm) == 3 && strings.ToLower(sm[1]) == base {
				n, _ := strconv.Atoi(sm[2])
				if n > 0 {
					parts[n] = true
					if n > maxPart {
						maxPart = n
					}
				}
			}
		}
		cnt := len(parts)
		if cnt == 0 {
			cnt = 1
		}
		for i := 1; i <= maxPart; i++ {
			if !parts[i] {
				return true, cnt, fmt.Sprintf("分卷不完整：缺少 .%03d（共检测到 %d 卷）", i, len(parts))
			}
		}
		return true, cnt, ""
	}
	return false, 1, ""
}
