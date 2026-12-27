package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// XunleiError is an error returned by the local xunlei-api process.
type XunleiError struct {
	Status  int
	Code    string
	Message string
}

func (e *XunleiError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("xunlei-api HTTP %d (%s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("xunlei-api HTTP %d: %s", e.Status, e.Message)
}

var errTaskNotFound = errors.New("xunlei task not found")

// XunleiBackend is the download backend used by jobs, follows and the status
// page. *XunleiClient talks to the loopback xunlei-api sidecar (Synology-style
// Xunlei web UI); *UgreenClient talks directly to Xunlei inside UGOS Pro.
type XunleiBackend interface {
	Device(ctx context.Context) (Device, error)
	Directories(ctx context.Context, path string) ([]XDirectory, string, error)
	Resolve(ctx context.Context, source string) (XResolution, error)
	CreateTask(ctx context.Context, idemKey, magnet, destinationPath, name string) (XTask, error)
	Task(ctx context.Context, id string) (XTask, error)
	DeleteTaskFiles(ctx context.Context, idemKey, id string) error
}

// XunleiClient talks to the xunlei-api sidecar over loopback HTTP.
type XunleiClient struct {
	base  string
	key   string
	http  *http.Client
	nowFn func() time.Time
}

func NewXunleiClient(base, key string, timeout time.Duration) *XunleiClient {
	if timeout <= 0 {
		timeout = 50 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = timeout
	return &XunleiClient{
		base: strings.TrimRight(base, "/"), key: key,
		http: &http.Client{Timeout: timeout, Transport: transport},
	}
}

func (c *XunleiClient) do(ctx context.Context, method, path string, body any, idemKey string) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func parseXunleiError(status int, raw []byte) error {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Operation struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"operation"`
	}
	_ = json.Unmarshal(raw, &env)
	if env.Error.Message != "" || env.Error.Code != "" {
		return &XunleiError{Status: status, Code: env.Error.Code, Message: env.Error.Message}
	}
	if env.Operation.Message != "" {
		return &XunleiError{Status: status, Code: env.Operation.Status, Message: env.Operation.Message}
	}
	return &XunleiError{Status: status, Message: http.StatusText(status)}
}

func (c *XunleiClient) Device(ctx context.Context) (Device, error) {
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	status, raw, err := c.do(dctx, http.MethodGet, "/v1/device", nil, "")
	if err != nil {
		return Device{}, err
	}
	if status < 200 || status >= 300 {
		return Device{}, parseXunleiError(status, raw)
	}
	var dev Device
	if err := json.Unmarshal(raw, &dev); err != nil {
		return Device{}, fmt.Errorf("invalid device response: %w", err)
	}
	return dev, nil
}

func (c *XunleiClient) Directories(ctx context.Context, path string) ([]XDirectory, string, error) {
	p := "/v1/directories"
	if path != "" {
		p += "?path=" + url.QueryEscape(path)
	}
	status, raw, err := c.do(ctx, http.MethodGet, p, nil, "")
	if err != nil {
		return nil, "", err
	}
	if status < 200 || status >= 300 {
		return nil, "", parseXunleiError(status, raw)
	}
	var page struct {
		Directories []XDirectory `json:"directories"`
		ParentPath  string       `json:"parent_path"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, "", fmt.Errorf("invalid directories response: %w", err)
	}
	return page.Directories, page.ParentPath, nil
}

func (c *XunleiClient) Resolve(ctx context.Context, source string) (XResolution, error) {
	status, raw, err := c.do(ctx, http.MethodPost, "/v1/resources/resolve", map[string]string{"url": source}, "")
	if err != nil {
		return XResolution{}, err
	}
	if status < 200 || status >= 300 {
		return XResolution{}, parseXunleiError(status, raw)
	}
	var res XResolution
	if err := json.Unmarshal(raw, &res); err != nil {
		return XResolution{}, fmt.Errorf("invalid resolve response: %w", err)
	}
	return res, nil
}

// CreateTask creates a download in the given Xunlei display directory. The
// idempotency key must be stable for retries of the same logical request.
func (c *XunleiClient) CreateTask(ctx context.Context, idemKey, magnet, destinationPath, name string) (XTask, error) {
	body := map[string]any{"url": magnet}
	if destinationPath != "" {
		body["destination_path"] = destinationPath
	}
	if name != "" {
		body["name"] = name
	}
	status, raw, err := c.do(ctx, http.MethodPost, "/v1/tasks", body, idemKey)
	if err != nil {
		return XTask{}, err
	}
	if status < 200 || status >= 300 {
		return XTask{}, parseXunleiError(status, raw)
	}
	var env struct {
		Operation struct {
			ID      string          `json:"id"`
			Status  string          `json:"status"`
			Message string          `json:"message"`
			Result  json.RawMessage `json:"result"`
		} `json:"operation"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return XTask{}, fmt.Errorf("invalid create-task response: %w", err)
	}
	if env.Operation.Status == "failed" || env.Operation.Status == "unknown_outcome" || env.Operation.Status == "planned" {
		return XTask{}, &XunleiError{Status: status, Code: env.Operation.Status, Message: env.Operation.Message}
	}
	var task XTask
	if len(env.Operation.Result) > 0 && string(env.Operation.Result) != "null" {
		if err := json.Unmarshal(env.Operation.Result, &task); err != nil {
			return XTask{}, fmt.Errorf("invalid create-task result: %w", err)
		}
	}
	if task.ID == "" {
		return XTask{}, errors.New("xunlei-api accepted the task but returned no task id")
	}
	return task, nil
}

func (c *XunleiClient) Task(ctx context.Context, id string) (XTask, error) {
	status, raw, err := c.do(ctx, http.MethodGet, "/v1/tasks/"+url.PathEscape(id), nil, "")
	if err != nil {
		return XTask{}, err
	}
	if status == http.StatusNotFound {
		return XTask{}, errTaskNotFound
	}
	if status < 200 || status >= 300 {
		return XTask{}, parseXunleiError(status, raw)
	}
	var task XTask
	if err := json.Unmarshal(raw, &task); err != nil {
		return XTask{}, fmt.Errorf("invalid task response: %w", err)
	}
	return task, nil
}

// DeleteTaskFiles asks Xunlei to remove a task and its partial files. It is
// used for trials that failed the speed test and for cancelled downloads.
func (c *XunleiClient) DeleteTaskFiles(ctx context.Context, idemKey, id string) error {
	status, raw, err := c.do(ctx, http.MethodDelete, "/v1/tasks/"+url.PathEscape(id)+"?delete_files=true", nil, idemKey)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil
	}
	if status < 200 || status >= 300 {
		return parseXunleiError(status, raw)
	}
	var env struct {
		Operation struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"operation"`
	}
	_ = json.Unmarshal(raw, &env)
	if env.Operation.Status == "failed" {
		return &XunleiError{Status: status, Code: env.Operation.Status, Message: env.Operation.Message}
	}
	return nil
}
