package links

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// TorrentToMagnet parses a bencoded .torrent file in pure Go stdlib, hashes the raw
// `info` dictionary with SHA-1, and returns a magnet URI plus the torrent display name.
func TorrentToMagnet(data []byte) (magnetURI string, name string, infoHash string, err error) {
	if len(data) == 0 || data[0] != 'd' {
		return "", "", "", errors.New("无效的种子文件格式")
	}
	infoStart, infoEnd, dn, err := findTorrentInfoSpan(data)
	if err != nil {
		return "", "", "", err
	}
	sum := sha1.Sum(data[infoStart:infoEnd])
	infoHash = strings.ToUpper(hex.EncodeToString(sum[:]))
	name = strings.TrimSpace(dn)
	magnetURI = "magnet:?xt=urn:btih:" + infoHash
	if name != "" {
		magnetURI += "&dn=" + url.QueryEscape(name)
	}
	return magnetURI, name, infoHash, nil
}

func findTorrentInfoSpan(data []byte) (start, end int, name string, err error) {
	pos := 1 // skip leading 'd'
	for pos < len(data) && data[pos] != 'e' {
		key, nextPos, err := readBencodeBytes(data, pos)
		if err != nil {
			return 0, 0, "", err
		}
		pos = nextPos
		valStart := pos
		valEnd, err := skipBencodeValue(data, pos)
		if err != nil {
			return 0, 0, "", err
		}
		if string(key) == "info" {
			dn := extractInfoName(data[valStart:valEnd])
			return valStart, valEnd, dn, nil
		}
		pos = valEnd
	}
	return 0, 0, "", errors.New("种子文件缺少 info 字段")
}

func extractInfoName(infoDict []byte) string {
	if len(infoDict) < 2 || infoDict[0] != 'd' {
		return ""
	}
	pos := 1
	var fallback string
	for pos < len(infoDict) && infoDict[pos] != 'e' {
		key, nextPos, err := readBencodeBytes(infoDict, pos)
		if err != nil {
			break
		}
		pos = nextPos
		k := string(key)
		if k == "name.utf-8" || k == "name" {
			val, endPos, err := readBencodeBytes(infoDict, pos)
			if err == nil {
				if k == "name.utf-8" {
					return string(val)
				}
				fallback = string(val)
				pos = endPos
				continue
			}
		}
		endPos, err := skipBencodeValue(infoDict, pos)
		if err != nil {
			break
		}
		pos = endPos
	}
	return fallback
}

func readBencodeBytes(data []byte, pos int) ([]byte, int, error) {
	colon := pos
	for colon < len(data) && data[colon] >= '0' && data[colon] <= '9' {
		colon++
	}
	if colon == pos || colon >= len(data) || data[colon] != ':' {
		return nil, 0, fmt.Errorf("invalid bencode string at %d", pos)
	}
	n, err := strconv.Atoi(string(data[pos:colon]))
	if err != nil || n < 0 {
		return nil, 0, fmt.Errorf("invalid bencode length at %d", pos)
	}
	start := colon + 1
	if n > len(data)-start {
		return nil, 0, errors.New("unexpected EOF in bencode string")
	}
	end := start + n
	return data[start:end], end, nil
}

const maxBencodeDepth = 64

func skipBencodeValue(data []byte, pos int) (int, error) {
	return skipBencodeValueDepth(data, pos, 0)
}

func skipBencodeValueDepth(data []byte, pos, depth int) (int, error) {
	if depth > maxBencodeDepth {
		return 0, errors.New("torrent bencode nesting too deep")
	}
	if pos >= len(data) {
		return 0, errors.New("unexpected EOF in bencode value")
	}
	switch data[pos] {
	case 'i':
		pos++
		for pos < len(data) && data[pos] != 'e' {
			pos++
		}
		if pos >= len(data) {
			return 0, errors.New("unterminated bencode int")
		}
		return pos + 1, nil
	case 'l':
		pos++
		for pos < len(data) && data[pos] != 'e' {
			next, err := skipBencodeValueDepth(data, pos, depth+1)
			if err != nil {
				return 0, err
			}
			pos = next
		}
		if pos >= len(data) {
			return 0, errors.New("unterminated bencode list")
		}
		return pos + 1, nil
	case 'd':
		pos++
		for pos < len(data) && data[pos] != 'e' {
			_, next, err := readBencodeBytes(data, pos)
			if err != nil {
				return 0, err
			}
			valEnd, err := skipBencodeValueDepth(data, next, depth+1)
			if err != nil {
				return 0, err
			}
			pos = valEnd
		}
		if pos >= len(data) {
			return 0, errors.New("unterminated bencode dict")
		}
		return pos + 1, nil
	default:
		if data[pos] >= '0' && data[pos] <= '9' {
			_, end, err := readBencodeBytes(data, pos)
			return end, err
		}
		return 0, fmt.Errorf("unexpected bencode token %q at %d", data[pos], pos)
	}
}
