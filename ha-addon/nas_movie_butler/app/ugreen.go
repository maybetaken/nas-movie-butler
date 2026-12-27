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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UgreenClient talks directly to the Xunlei app inside UGOS Pro (UGREEN NAS).
// UGREEN exposes Xunlei through its nginx gateway at
// http://NAS:9999/ugreen/v1/thunder. Because the normal gateway entry needs a
// UGOS web session, the client reads the Xunlei pan-auth token from a
// LAN/key-protected /raw/ location on the same gateway and refreshes it
// automatically before it expires.
type UgreenClient struct {
	base         string
	rawURL       string
	rawKey       string
	staticToken  string
	deviceSpace  string
	preferredDir string
	http         *http.Client
	now          func() time.Time

	mu          sync.Mutex
	cachedToken string
	tokenAt     time.Time
	target      string
	folder      XDirectory
	folderAt    time.Time

	createMu sync.Mutex
	created  map[string]string // idempotency key -> Xunlei task id
}

// UgreenError is an error returned by the UGREEN Xunlei API.
type UgreenError struct {
	HTTPStatus int
	Code       int
	Message    string
}

func (e *UgreenError) Error() string {
	return fmt.Sprintf("ugreen xunlei error (http=%d code=%d): %s", e.HTTPStatus, e.Code, e.Message)
}

var ugTokenPattern = regexp.MustCompile(`function\s+uiauth\s*\([^)]*\)\s*\{\s*return\s*["']([^"']+)["']`)

func normalizeUgreenBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	base = strings.TrimSuffix(base, "/raw")
	base = strings.TrimRight(base, "/")
	return base
}

// UgreenOrigin returns the UGOS web origin for the "administrator login" link.
func UgreenOrigin(base string) string {
	u, err := url.Parse(normalizeUgreenBase(base))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/"
}

func NewUgreenClient(cfg Config) *UgreenClient {
	if cfg.XunleiHTTPTimeout <= 0 {
		cfg.XunleiHTTPTimeout = 50 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = cfg.XunleiHTTPTimeout
	base := normalizeUgreenBase(cfg.UgreenBaseURL)
	rawURL := strings.TrimSpace(cfg.UgreenRawURL)
	if rawURL == "" && base != "" {
		rawURL = base + "/raw/"
	}
	space := strings.TrimSpace(cfg.UgreenDeviceSpace)
	if space == "" {
		space = "DEVICESPACE:1000"
	}
	return &UgreenClient{
		base: base, rawURL: rawURL, rawKey: strings.TrimSpace(cfg.UgreenRawKey),
		staticToken: strings.TrimSpace(cfg.UgreenPanAuth), deviceSpace: space,
		preferredDir: strings.TrimSpace(cfg.DefaultDir),
		http:         &http.Client{Timeout: cfg.XunleiHTTPTimeout, Transport: transport},
		now:          time.Now, created: map[string]string{},
	}
}

// token returns a Xunlei pan-auth token. A manually supplied token is used
// as-is; otherwise the token page is fetched and cached for six hours.
func (c *UgreenClient) panAuth(ctx context.Context) (string, error) {
	if c.staticToken != "" {
		return c.staticToken, nil
	}
	c.mu.Lock()
	if c.cachedToken != "" && c.now().Sub(c.tokenAt) < 6*time.Hour {
		tok := c.cachedToken
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	if c.rawURL == "" {
		return "", errors.New("UGREEN raw token URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	if c.rawKey != "" {
		req.Header.Set("X-Thunder-Raw-Key", c.rawKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("cannot reach UGREEN Xunlei token page: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", fmt.Errorf("cannot read UGREEN Xunlei token page: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("UGREEN Xunlei token page returned HTTP %d (check the raw location and raw key)", resp.StatusCode)
	}
	m := ugTokenPattern.FindSubmatch(body)
	if len(m) != 2 {
		return "", errors.New("UGREEN Xunlei token page did not contain a uiauth token")
	}
	tok := string(m[1])
	c.mu.Lock()
	c.cachedToken, c.tokenAt = tok, c.now()
	c.mu.Unlock()
	return tok, nil
}

func (c *UgreenClient) invalidateToken(tok string) {
	if c.staticToken != "" {
		return
	}
	c.mu.Lock()
	if c.cachedToken == tok {
		c.cachedToken = ""
		c.tokenAt = time.Time{}
	}
	c.mu.Unlock()
}

func ugScalar(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func ugInt(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(ugScalar(raw))
	if s == "" {
		return 0, false
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(f), true
	}
	return 0, false
}

func ugBool(raw json.RawMessage) bool {
	s := strings.ToLower(strings.TrimSpace(ugScalar(raw)))
	return s == "true" || s == "1"
}

func ugErrorFrom(status int, raw []byte) error {
	var env struct {
		Error            json.RawMessage `json:"error"`
		ErrorCode        int             `json:"error_code"`
		ErrorDescription string          `json:"error_description"`
		Message          string          `json:"message"`
		Msg              string          `json:"msg"`
		HttpStatus       json.RawMessage `json:"HttpStatus"`
	}
	_ = json.Unmarshal(raw, &env)
	msg := env.ErrorDescription
	if msg == "" {
		msg = env.Message
	}
	if msg == "" {
		msg = env.Msg
	}
	if msg == "" && len(env.Error) > 0 {
		msg = ugScalar(env.Error)
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	code := env.ErrorCode
	if code == 0 {
		if hs, ok := ugInt(env.HttpStatus); ok {
			code = int(hs)
		}
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return &UgreenError{HTTPStatus: status, Code: code, Message: msg}
}

func ugAuthFailure(raw []byte) bool {
	low := strings.ToLower(string(raw))
	if strings.Contains(low, "permission_deny") || strings.Contains(low, "checkauth failed") || strings.Contains(low, "not login") || strings.Contains(low, "refresh token not found") {
		return true
	}
	if strings.Contains(low, "token") && (strings.Contains(low, "invalid") || strings.Contains(low, "expired") || strings.Contains(low, "cannot be empty")) {
		return true
	}
	return false
}

// do performs one UGREEN Xunlei API call. On an expired token it refreshes
// the token and retries once (mutating calls are safe here because an auth
// rejection means the request was not executed).
func (c *UgreenClient) do(ctx context.Context, method, path string, query url.Values, body any) (int, []byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.panAuth(ctx)
		if err != nil {
			return 0, nil, err
		}
		u := c.base + path
		q := url.Values{}
		for k, vs := range query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		q.Set("pan_auth", token)
		q.Set("device_space", c.deviceSpace)
		u += "?" + q.Encode()

		var reader io.Reader
		if body != nil {
			rawBody, err := json.Marshal(body)
			if err != nil {
				return 0, nil, err
			}
			reader = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, reader)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "nas-movie-butler")
		req.Header.Set("device-space", c.deviceSpace)
		req.Header.Set("pan-auth", token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return 0, nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return resp.StatusCode, nil, err
		}
		if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || ugAuthFailure(raw)) && attempt == 0 && c.staticToken == "" {
			c.invalidateToken(token)
			continue
		}
		return resp.StatusCode, raw, nil
	}
	return 0, nil, errors.New("UGREEN Xunlei authentication failed")
}

type ugWatch struct {
	Target        string `json:"target"`
	ClientVersion string `json:"client_version"`
	ProductName   string `json:"product_name"`
	User          struct {
		ID json.RawMessage `json:"id"`
	} `json:"user"`
	Downloads []struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		IsRootPath bool   `json:"is_root_path"`
	} `json:"downloads"`
}

func (c *UgreenClient) watch(ctx context.Context) (ugWatch, error) {
	query := url.Values{"space": {c.deviceSpace}}
	status, raw, err := c.do(ctx, http.MethodPost, "/device/info/watch", query, map[string]any{})
	if err != nil {
		return ugWatch{}, err
	}
	if status < 200 || status >= 300 {
		return ugWatch{}, ugErrorFrom(status, raw)
	}
	var w ugWatch
	if err := json.Unmarshal(raw, &w); err != nil {
		return ugWatch{}, fmt.Errorf("invalid UGREEN device response: %w", err)
	}
	if w.Target == "" {
		return ugWatch{}, errors.New("UGREEN Xunlei did not return a download space")
	}
	c.mu.Lock()
	changed := c.target != "" && c.target != w.Target
	c.target = w.Target
	if changed {
		c.folder = XDirectory{}
		c.folderAt = time.Time{}
	}
	c.mu.Unlock()
	return w, nil
}

func (c *UgreenClient) currentTarget(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.target != "" {
		t := c.target
		c.mu.Unlock()
		return t, nil
	}
	c.mu.Unlock()
	w, err := c.watch(ctx)
	if err != nil {
		return "", err
	}
	return w.Target, nil
}

// Device implements XunleiBackend.
func (c *UgreenClient) Device(ctx context.Context) (Device, error) {
	w, err := c.watch(ctx)
	if err != nil {
		return Device{}, err
	}
	userID := strings.TrimSpace(ugScalar(w.User.ID))
	loggedIn := userID != "" && userID != "0"
	version := w.ClientVersion
	if version == "" {
		version = w.ProductName
	}
	return Device{ID: w.Target, Version: version, Online: true, LoggedIn: loggedIn}, nil
}

type ugFolder struct {
	ID        string
	Name      string
	RealPath  string
	Writable  bool
	IsDefault bool
}

func (c *UgreenClient) defaultFolder(ctx context.Context) (XDirectory, string, error) {
	target, err := c.currentTarget(ctx)
	if err != nil {
		return XDirectory{}, "", err
	}
	c.mu.Lock()
	if c.folder.ID != "" && c.now().Sub(c.folderAt) < 5*time.Minute {
		d := c.folder
		c.mu.Unlock()
		return d, target, nil
	}
	c.mu.Unlock()

	query := url.Values{"space": {target}, "parent_id": {""}, "limit": {"100"}}
	status, raw, err := c.do(ctx, http.MethodGet, "/drive/v1/files", query, nil)
	if err != nil {
		return XDirectory{}, "", err
	}
	if status < 200 || status >= 300 {
		return XDirectory{}, "", ugErrorFrom(status, raw)
	}
	var page struct {
		Files []struct {
			Kind   string                     `json:"kind"`
			ID     string                     `json:"id"`
			Name   string                     `json:"name"`
			Params map[string]json.RawMessage `json:"params"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return XDirectory{}, "", fmt.Errorf("invalid UGREEN folder list: %w", err)
	}
	folders := make([]ugFolder, 0)
	for _, f := range page.Files {
		if f.Kind != "drive#folder" {
			continue
		}
		realPath := ugScalar(f.Params["RealPath"])
		if realPath == "" {
			continue
		}
		folders = append(folders, ugFolder{
			ID: f.ID, Name: strings.TrimRight(f.Name, "/"), RealPath: realPath,
			Writable: ugScalar(f.Params["is_write"]) != "false", IsDefault: ugBool(f.Params["default"]),
		})
	}
	if len(folders) == 0 {
		return XDirectory{}, "", errors.New("UGREEN Xunlei has no download folders")
	}
	want := cleanDirPath(c.preferredDir)
	chosen := -1
	if want != "" {
		for i, f := range folders {
			if cleanDirPath(f.RealPath) == want {
				chosen = i
				break
			}
		}
	}
	if chosen < 0 {
		// On UGREEN NAS the Xunlei app normally saves into "迅雷下载"; prefer
		// that folder when the user has not explicitly chosen another one.
		for i, f := range folders {
			if strings.Contains(f.RealPath, "迅雷下载") || strings.Contains(f.Name, "迅雷下载") {
				chosen = i
				break
			}
		}
	}
	if chosen < 0 {
		for i, f := range folders {
			if f.IsDefault || f.Writable {
				chosen = i
				break
			}
		}
	}
	if chosen < 0 {
		chosen = 0
	}
	f := folders[chosen]
	dir := XDirectory{ID: f.ID, Name: f.Name, Path: f.RealPath, DisplayPath: strings.TrimRight(f.RealPath, "/"), Writable: true}
	if dir.DisplayPath == "" {
		dir.DisplayPath = "/" + dir.Name
	}
	c.mu.Lock()
	c.folder, c.folderAt = dir, c.now()
	c.mu.Unlock()
	return dir, target, nil
}

func cleanDirPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return s
}

// Directories implements XunleiBackend. Only the active default folder is
// exposed so the app keeps downloading to the same place Xunlei uses.
func (c *UgreenClient) Directories(ctx context.Context, path string) ([]XDirectory, string, error) {
	dir, _, err := c.defaultFolder(ctx)
	if err != nil {
		return nil, "", err
	}
	return []XDirectory{dir}, "/", nil
}

func parseUGResource(raw json.RawMessage) (XResource, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return XResource{}, err
	}
	r := XResource{ID: ugScalar(obj["id"]), Name: ugScalar(obj["name"])}
	if n, ok := ugInt(obj["file_count"]); ok {
		r.FileCount = int(n)
	}
	if n, ok := ugInt(obj["file_size"]); ok {
		r.SizeBytes = &n
	}
	if n, ok := ugInt(obj["file_index"]); ok {
		idx := int(n)
		r.FileIndex = &idx
	}
	if dirRaw, ok := obj["dir"]; ok && len(dirRaw) > 0 && string(dirRaw) != "null" {
		var dir struct {
			Resources []json.RawMessage `json:"resources"`
		}
		if json.Unmarshal(dirRaw, &dir) == nil {
			for _, child := range dir.Resources {
				cr, err := parseUGResource(child)
				if err != nil {
					return XResource{}, err
				}
				r.Resources = append(r.Resources, cr)
			}
		}
	}
	return r, nil
}

// Resolve implements XunleiBackend.
func (c *UgreenClient) Resolve(ctx context.Context, source string) (XResolution, error) {
	status, raw, err := c.do(ctx, http.MethodPost, "/drive/v1/resource/list", nil, map[string]any{"urls": source, "page_size": 1000})
	if err != nil {
		return XResolution{}, err
	}
	if status < 200 || status >= 300 {
		return XResolution{}, ugErrorFrom(status, raw)
	}
	var env struct {
		ListID string `json:"list_id"`
		List   struct {
			Resources     []json.RawMessage `json:"resources"`
			NextPageToken string            `json:"next_page_token"`
			HasMore       bool              `json:"has_more"`
		} `json:"list"`
		NextPageToken string `json:"next_page_token"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return XResolution{}, fmt.Errorf("invalid UGREEN resolve response: %w", err)
	}
	if len(env.List.Resources) == 0 {
		return XResolution{}, &UgreenError{HTTPStatus: status, Message: "Xunlei returned no downloadable resources"}
	}
	res := XResolution{ID: env.ListID, URL: source, Complete: env.List.NextPageToken == "" && env.NextPageToken == "" && !env.List.HasMore}
	for _, rr := range env.List.Resources {
		r, err := parseUGResource(rr)
		if err != nil {
			return XResolution{}, fmt.Errorf("invalid UGREEN resource: %w", err)
		}
		res.Resources = append(res.Resources, r)
	}
	return res, nil
}

// CreateTask implements XunleiBackend. destinationPath is accepted for
// interface compatibility; the UGREEN client always uses the chosen default
// folder so the app and Xunlei stay consistent.
func (c *UgreenClient) CreateTask(ctx context.Context, idemKey, magnet, destinationPath, name string) (XTask, error) {
	c.createMu.Lock()
	defer c.createMu.Unlock()

	c.mu.Lock()
	if idemKey != "" {
		if id, ok := c.created[idemKey]; ok {
			c.mu.Unlock()
			return c.Task(ctx, id)
		}
	}
	c.mu.Unlock()

	res, err := c.Resolve(ctx, magnet)
	if err != nil {
		return XTask{}, err
	}
	if len(res.Resources) == 0 {
		return XTask{}, errors.New("UGREEN Xunlei returned no downloadable resource")
	}
	top := res.Resources[0]
	taskName := strings.TrimSpace(name)
	if taskName == "" {
		taskName = strings.TrimSpace(top.Name)
	}
	if taskName == "" {
		if _, _, dn, _, ok := parseMagnet(magnet); ok && dn != "" {
			taskName = dn
		}
	}
	if taskName == "" {
		taskName = "download"
	}
	folder, target, err := c.defaultFolder(ctx)
	if err != nil {
		return XTask{}, err
	}
	size := int64(0)
	if top.SizeBytes != nil && *top.SizeBytes > 0 {
		size = *top.SizeBytes
	}
	if size <= 0 {
		// With file_size=0 UGREEN Xunlei accepts the task but leaves it
		// pending forever instead of downloading. Report failure so the job
		// can fall back to another candidate.
		return XTask{}, errors.New("UGREEN Xunlei returned no file size for this magnet")
	}
	count := top.FileCount
	if count < 1 {
		count = 1
	}
	payload := map[string]any{
		"type": "user#download-url", "name": taskName, "file_name": taskName,
		"file_size": strconv.FormatInt(size, 10), "space": target,
		"params": map[string]string{
			"target": target, "url": magnet, "total_file_count": strconv.Itoa(count),
			"parent_folder_id": folder.ID, "parent_folder_path": folder.Path,
			// UGREEN Xunlei 3.23.x only starts downloading when file_id is the
			// resolved resource id. Omitting sub_file_index selects all files.
			"mime_type": "", "file_id": top.ID,
		},
	}
	status, raw, err := c.do(ctx, http.MethodPost, "/drive/v1/task", nil, payload)
	if err != nil {
		return XTask{}, err
	}
	if status < 200 || status >= 300 {
		return XTask{}, ugErrorFrom(status, raw)
	}
	var env struct {
		HttpStatus json.RawMessage `json:"HttpStatus"`
		Task       json.RawMessage `json:"task"`
		Error      json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return XTask{}, fmt.Errorf("invalid UGREEN create-task response: %w", err)
	}
	if hs, ok := ugInt(env.HttpStatus); ok && hs != 0 {
		return XTask{}, ugErrorFrom(status, raw)
	}
	if len(env.Error) > 0 && string(env.Error) != "null" && string(env.Error) != `""` {
		return XTask{}, ugErrorFrom(status, raw)
	}
	taskRaw := env.Task
	if len(taskRaw) == 0 || string(taskRaw) == "null" {
		taskRaw = raw
	}
	task, err := normalizeUGTask(taskRaw)
	if err != nil {
		return XTask{}, fmt.Errorf("invalid UGREEN task in response: %w", err)
	}
	if task.ID == "" {
		return XTask{}, errors.New("UGREEN Xunlei accepted the task but returned no task id")
	}
	c.mu.Lock()
	if idemKey != "" {
		c.created[idemKey] = task.ID
	}
	c.mu.Unlock()
	return task, nil
}

func normalizeUGTask(raw json.RawMessage) (XTask, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return XTask{}, err
	}
	params := map[string]string{}
	if p, ok := obj["params"]; ok {
		var pm map[string]json.RawMessage
		if json.Unmarshal(p, &pm) == nil {
			for k, v := range pm {
				params[k] = ugScalar(v)
			}
		}
	}
	phase := ugScalar(obj["phase"])
	status := map[string]string{
		"PHASE_TYPE_PENDING": "pending", "PHASE_TYPE_RUNNING": "running",
		"PHASE_TYPE_PAUSED": "paused", "PHASE_TYPE_COMPLETE": "complete", "PHASE_TYPE_ERROR": "error",
	}[phase]
	if status == "" {
		status = "unknown"
	}
	t := XTask{
		ID: ugScalar(obj["id"]), Name: ugScalar(obj["name"]), Phase: phase, Status: status,
		Message: ugScalar(obj["message"]), URL: params["url"],
	}
	if n, ok := ugInt(obj["file_size"]); ok && n > 0 {
		t.SizeBytes = &n
	}
	if n, ok := ugInt(obj["progress"]); ok && n >= 0 && n <= 100 {
		f := float64(n)
		t.Progress = &f
	} else if n, ok := ugInt(obj["progress"]); ok && n > 100 {
		f := float64(n) / 100
		if f > 100 {
			f = 100
		}
		t.Progress = &f
	}
	if n, ok := ugInt(json.RawMessage(strconv.Quote(params["download_size"]))); ok && n >= 0 {
		t.DownloadedBytes = &n
	}
	if t.DownloadedBytes == nil {
		// UGREEN's task list usually exposes checked_size while download_size
		// stays absent; use it for the size/progress display.
		if n, ok := ugInt(json.RawMessage(strconv.Quote(params["checked_size"]))); ok && n > 0 {
			t.DownloadedBytes = &n
		}
	}
	if n, ok := ugInt(json.RawMessage(strconv.Quote(params["speed"]))); ok && n > 0 {
		t.SpeedBytesPerSecond = n
	}
	if status == "complete" {
		v := 100.0
		t.Progress = &v
		t.SpeedBytesPerSecond = 0
		if t.DownloadedBytes == nil && t.SizeBytes != nil {
			n := *t.SizeBytes
			t.DownloadedBytes = &n
		}
	} else if t.Progress == nil && t.SizeBytes != nil && *t.SizeBytes > 0 && t.DownloadedBytes != nil && *t.DownloadedBytes > 0 {
		v := float64(*t.DownloadedBytes) / float64(*t.SizeBytes) * 100
		if v > 100 {
			v = 100
		}
		t.Progress = &v
	}
	return t, nil
}

// Task implements XunleiBackend.
func (c *UgreenClient) Task(ctx context.Context, id string) (XTask, error) {
	target, err := c.currentTarget(ctx)
	if err != nil {
		return XTask{}, err
	}
	query := url.Values{"space": {target}, "limit": {"100"}}
	status, raw, err := c.do(ctx, http.MethodGet, "/drive/v1/tasks", query, nil)
	if err != nil {
		return XTask{}, err
	}
	if status < 200 || status >= 300 {
		return XTask{}, ugErrorFrom(status, raw)
	}
	var page struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return XTask{}, fmt.Errorf("invalid UGREEN task list: %w", err)
	}
	for _, tr := range page.Tasks {
		t, err := normalizeUGTask(tr)
		if err != nil || t.ID != id {
			continue
		}
		return t, nil
	}
	return XTask{}, errTaskNotFound
}

// ActiveDownloadCount counts tasks that currently occupy Xunlei download
// slots (running or waiting in its queue). Paused, completed and errored
// tasks do not count.
func (c *UgreenClient) ActiveDownloadCount(ctx context.Context) (int, error) {
	target, err := c.currentTarget(ctx)
	if err != nil {
		return 0, err
	}
	query := url.Values{"space": {target}, "limit": {"100"}}
	status, raw, err := c.do(ctx, http.MethodGet, "/drive/v1/tasks", query, nil)
	if err != nil {
		return 0, err
	}
	if status < 200 || status >= 300 {
		return 0, ugErrorFrom(status, raw)
	}
	var page struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return 0, fmt.Errorf("invalid UGREEN task list: %w", err)
	}
	count := 0
	for _, tr := range page.Tasks {
		t, err := normalizeUGTask(tr)
		if err != nil {
			continue
		}
		switch t.Phase {
		case "PHASE_TYPE_RUNNING", "PHASE_TYPE_PENDING":
			count++
		}
	}
	return count, nil
}

// DeleteTaskFiles implements XunleiBackend. On UGREEN firmware 3.23.x,
// deleting an in-progress task removes it together with its partial files.
func (c *UgreenClient) DeleteTaskFiles(ctx context.Context, idemKey, id string) error {
	target, err := c.currentTarget(ctx)
	if err != nil {
		return err
	}
	query := url.Values{"space": {target}, "task_ids": {id}}
	status, raw, err := c.do(ctx, http.MethodDelete, "/drive/v1/tasks", query, map[string]any{})
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil
	}
	if status < 200 || status >= 300 {
		return ugErrorFrom(status, raw)
	}
	if ugAuthFailure(raw) {
		return ugErrorFrom(status, raw)
	}
	return nil
}
