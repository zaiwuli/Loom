package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

var ErrDisabled = errors.New("ocr service not configured")

type HealthStatus struct {
	OK          bool   `json:"ok"`
	Service     string `json:"service"`
	ModelLoaded bool   `json:"model_loaded"`
}

type Result struct {
	OK    bool     `json:"ok"`
	Lines []string `json:"lines"`
	Text  string   `json:"text"`
}

// Client talks to the optional loom-ocr sidecar container over HTTP.
type Client struct {
	endpoint   string
	httpClient *http.Client
}

func NewClient(endpoint string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		endpoint:   strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		httpClient: httpClient,
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.endpoint != ""
}

func (c *Client) Health(ctx context.Context) (HealthStatus, error) {
	if !c.Enabled() {
		return HealthStatus{}, ErrDisabled
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/health", nil)
	if err != nil {
		return HealthStatus{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return HealthStatus{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthStatus{}, fmt.Errorf("ocr health HTTP %d", resp.StatusCode)
	}
	var st HealthStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&st); err != nil {
		return HealthStatus{}, err
	}
	return st, nil
}

func (c *Client) Recognize(ctx context.Context, filename string, imgBytes []byte) (Result, error) {
	if !c.Enabled() {
		return Result{}, ErrDisabled
	}
	if filename == "" {
		filename = "image.png"
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return Result{}, err
	}
	if _, err := part.Write(imgBytes); err != nil {
		return Result{}, err
	}
	if err := mw.Close(); err != nil {
		return Result{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/ocr", &body)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Result{}, fmt.Errorf("ocr HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out Result
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&out); err != nil {
		return Result{}, err
	}
	return out, nil
}
