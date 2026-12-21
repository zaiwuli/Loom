package extract

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const MaxRemoteZipPeekBytes int64 = 16 << 20 // 16 MiB cap on central-directory range reads

var (
	ErrRangeNotSupported = errors.New("remote server does not support HTTP Range requests")
	ErrPeekLimitExceeded = errors.New("remote zip central directory exceeds 16 MiB safety limit")
)

// ZipEntry summarizes a single entry read from a remote ZIP central directory.
type ZipEntry struct {
	Name             string `json:"name"`
	UncompressedSize uint64 `json:"uncompressed_size"`
	CompressedSize   uint64 `json:"compressed_size"`
	IsDir            bool   `json:"is_dir"`
	Encrypted        bool   `json:"encrypted"`
	NonUTF8          bool   `json:"non_utf8"`
}

// RangeReaderAt adapts an HTTP endpoint supporting Range requests to io.ReaderAt.
type RangeReaderAt struct {
	ctx          context.Context
	client       *http.Client
	url          string
	header       http.Header
	size         int64
	maxTotalRead int64
	totalRead    int64
}

// NewRangeReaderAt probes remote file size via a 1-byte Range request and verifies
// that the origin actually supports HTTP 206 Partial Content.
func NewRangeReaderAt(ctx context.Context, client *http.Client, rawURL string, header http.Header) (*RangeReaderAt, error) {
	if client == nil {
		// Fallback must still be bounded: callers normally pass a client
		// with a timeout, but a bare DefaultClient would hang forever.
		client = &http.Client{Timeout: 30 * time.Second}
	}
	size, err := probeRemoteSize(ctx, client, rawURL, header)
	if err != nil {
		return nil, err
	}
	return &RangeReaderAt{
		ctx:          ctx,
		client:       client,
		url:          rawURL,
		header:       header.Clone(),
		size:         size,
		maxTotalRead: MaxRemoteZipPeekBytes,
	}, nil
}

func (r *RangeReaderAt) Size() int64 { return r.size }

func (r *RangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 || off >= r.size {
		return 0, io.EOF
	}
	end := off + int64(len(p)) - 1
	if end >= r.size {
		end = r.size - 1
	}

	expected := int(end - off + 1)
	if r.maxTotalRead > 0 && atomic.AddInt64(&r.totalRead, int64(expected)) > r.maxTotalRead {
		return 0, ErrPeekLimitExceeded
	}
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return 0, err
	}
	for k, vals := range r.header {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))

	resp, err := r.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK && off > 0 {
		return 0, ErrRangeNotSupported
	}
	if resp.StatusCode != http.StatusPartialContent && !(resp.StatusCode == http.StatusOK && off == 0) {
		return 0, fmt.Errorf("range request failed: HTTP %d", resp.StatusCode)
	}

	n, err := io.ReadFull(resp.Body, p[:expected])
	if err == io.ErrUnexpectedEOF {
		return n, io.EOF
	}
	if err != nil {
		return n, err
	}
	if expected < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// PeekRemoteZip lists entries inside a remote ZIP archive using HTTP Range requests only.
func PeekRemoteZip(ctx context.Context, client *http.Client, rawURL string, header http.Header) ([]ZipEntry, error) {
	ra, err := NewRangeReaderAt(ctx, client, rawURL, header)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(ra, ra.Size())
	if err != nil {
		return nil, fmt.Errorf("open remote zip: %w", err)
	}
	entries := make([]ZipEntry, 0, len(zr.File))
	for _, f := range zr.File {
		entries = append(entries, ZipEntry{
			Name:             f.Name,
			UncompressedSize: f.UncompressedSize64,
			CompressedSize:   f.CompressedSize64,
			IsDir:            f.FileInfo().IsDir(),
			Encrypted:        (f.Flags & 0x1) != 0,
			NonUTF8:          f.NonUTF8,
		})
	}
	return entries, nil
}

func probeRemoteSize(ctx context.Context, client *http.Client, rawURL string, header http.Header) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	for k, vals := range header {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Range", "bytes=0-0")

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))

	if resp.StatusCode != http.StatusPartialContent {
		return 0, ErrRangeNotSupported
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if idx := strings.LastIndex(cr, "/"); idx != -1 {
			total, parseErr := strconv.ParseInt(strings.TrimSpace(cr[idx+1:]), 10, 64)
			if parseErr == nil && total > 0 {
				return total, nil
			}
		}
	}
	return 0, ErrRangeNotSupported
}
