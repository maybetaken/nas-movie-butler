package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeUGTask struct {
	ID            string
	Name          string
	URL           string
	Polls         int
	Deleted       bool
	Speed         int64
	CompleteAfter int
}

type fakeUgreen struct {
	t            *testing.T
	mu           sync.Mutex
	srv          *httptest.Server
	currentToken string
	rawFetches   int
	target       string
	folderID     string
	folderPath   string
	tasks        map[string]*fakeUGTask
	nextID       int
	createBodies []map[string]any
	deletedIDs   []string
	resolveCalls int
}

func newFakeUgreen(t *testing.T) *fakeUgreen {
	fx := &fakeUgreen{
		t: t, currentToken: "TOKEN-ONE", target: "device_id#test", folderID: "folder-thunder",
		folderPath: "/volume1/迅雷下载/", tasks: map[string]*fakeUGTask{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ugreen/v1/thunder/raw/", fx.handleRaw)
	mux.HandleFunc("POST /ugreen/v1/thunder/device/info/watch", fx.authed(fx.handleWatch))
	mux.HandleFunc("GET /ugreen/v1/thunder/drive/v1/files", fx.authed(fx.handleFiles))
	mux.HandleFunc("POST /ugreen/v1/thunder/drive/v1/resource/list", fx.authed(fx.handleResolve))
	mux.HandleFunc("POST /ugreen/v1/thunder/drive/v1/task", fx.authed(fx.handleCreate))
	mux.HandleFunc("GET /ugreen/v1/thunder/drive/v1/tasks", fx.authed(fx.handleTasks))
	mux.HandleFunc("DELETE /ugreen/v1/thunder/drive/v1/tasks", fx.authed(fx.handleDelete))
	fx.srv = httptest.NewServer(mux)
	t.Cleanup(fx.srv.Close)
	return fx
}

func (fx *fakeUgreen) base() string { return fx.srv.URL + "/ugreen/v1/thunder" }

func (fx *fakeUgreen) handleRaw(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Thunder-Raw-Key") != "test-key" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fx.mu.Lock()
	fx.rawFetches++
	tok := fx.currentToken
	fx.mu.Unlock()
	_, _ = fmt.Fprintf(w, `<html><script>function uiauth(value){ return "%s" }</script></html>`, tok)
}

func (fx *fakeUgreen) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fx.mu.Lock()
		want := fx.currentToken
		fx.mu.Unlock()
		gotHeader := r.Header.Get("pan-auth")
		gotQuery := r.URL.Query().Get("pan_auth")
		if r.Header.Get("device-space") != "DEVICESPACE:1000" || gotHeader == "" || gotHeader != want || gotQuery != want || r.URL.Query().Get("device_space") != "DEVICESPACE:1000" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"permission_deny: checkAuth failed","error_code":403}`))
			return
		}
		next(w, r)
	}
}

func (fx *fakeUgreen) handleWatch(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"target": fx.target, "client_version": "3.23.7", "product_name": "绿联",
		"user": map[string]any{"id": "1096650217", "name": "tester"},
		"downloads": []map[string]any{
			{"name": "个人文件夹/", "path": "/home/tester/", "is_root_path": false},
			{"name": "共享文件夹/迅雷下载", "path": "/volume1/迅雷下载/", "is_root_path": false},
			{"name": "", "path": "/volume1/", "is_root_path": true},
		},
	})
}

func (fx *fakeUgreen) handleFiles(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("space") != fx.target || r.URL.Query().Get("parent_id") != "" {
		fx.t.Errorf("unexpected files query: %s", r.URL.RawQuery)
	}
	writeJSON(w, 200, map[string]any{
		"kind": "drive#fileList",
		"files": []map[string]any{
			{"kind": "drive#folder", "id": "folder-home", "name": "个人文件夹/", "params": map[string]any{"RealPath": "/home/tester/", "is_write": "true", "default": "true"}},
			{"kind": "drive#folder", "id": fx.folderID, "name": "共享文件夹/迅雷下载", "params": map[string]any{"RealPath": fx.folderPath, "is_write": "true"}},
			{"kind": "drive#folder", "id": "folder-volume", "name": "", "params": map[string]any{"RealPath": "/volume1/", "is_write": "true"}},
		},
	})
}

func (fx *fakeUgreen) handleResolve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URLs     any `json:"urls"`
		PageSize int `json:"page_size"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	fx.mu.Lock()
	fx.resolveCalls++
	fx.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"list_id": "list-1",
		"list": map[string]any{
			"page_size": 1000,
			"resources": []map[string]any{{
				"id": "res-0", "name": "庆余年 第03集 4K", "file_size": 2147483648, "file_count": 2, "is_dir": true,
				"dir": map[string]any{"resources": []map[string]any{
					{"id": "res-0-0", "name": "庆余年 第03集 4K.mp4", "file_size": 2147483000, "file_count": 1},
					{"id": "res-0-1", "name": "说明.txt", "file_size": 648, "file_count": 1, "file_index": 1},
				}},
			}},
		},
	})
}

func (fx *fakeUgreen) handleCreate(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	fx.mu.Lock()
	fx.createBodies = append(fx.createBodies, body)
	fx.nextID++
	id := fmt.Sprintf("ugtask-%d", fx.nextID)
	name, _ := body["name"].(string)
	params, _ := body["params"].(map[string]any)
	url, _ := params["url"].(string)
	task := &fakeUGTask{ID: id, Name: name, URL: url, Speed: 2 * 1024 * 1024, CompleteAfter: 3}
	fx.tasks[id] = task
	fx.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"HttpStatus": 0,
		"task": map[string]any{
			"id": id, "name": name, "type": "user#download-url", "phase": "PHASE_TYPE_PENDING",
			"file_size": "2147483648", "space": fx.target, "message": "等待中",
			"params": map[string]any{"url": url, "target": fx.target, "parent_folder_id": fx.folderID, "parent_folder_path": fx.folderPath},
		},
	})
}

func (fx *fakeUgreen) taskJSON(t *fakeUGTask) map[string]any {
	t.Polls++
	phase := "PHASE_TYPE_RUNNING"
	progress := 0
	speed := t.Speed
	downloaded := int64(2147483648 / 2)
	if t.Polls >= t.CompleteAfter {
		phase = "PHASE_TYPE_COMPLETE"
		progress = 100
		speed = 0
		downloaded = 2147483648
	}
	return map[string]any{
		"id": t.ID, "name": t.Name, "type": "user#download-url", "phase": phase,
		"file_size": "2147483648", "progress": progress,
		"params": map[string]any{"speed": fmt.Sprint(speed), "download_size": fmt.Sprint(downloaded), "url": t.URL, "target": fx.target},
	}
}

func (fx *fakeUgreen) handleTasks(w http.ResponseWriter, r *http.Request) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	tasks := make([]map[string]any, 0)
	for _, t := range fx.tasks {
		if t.Deleted {
			continue
		}
		tasks = append(tasks, fx.taskJSON(t))
	}
	writeJSON(w, 200, map[string]any{"HttpStatus": 0, "tasks": tasks})
}

func (fx *fakeUgreen) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("task_ids")
	if id == "" || r.URL.Query().Get("space") != fx.target {
		fx.t.Errorf("bad delete query: %s", r.URL.RawQuery)
	}
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if t, ok := fx.tasks[id]; ok {
		t.Deleted = true
	}
	fx.deletedIDs = append(fx.deletedIDs, id)
	writeJSON(w, 200, map[string]any{})
}

func ugTestConfig(fx *fakeUgreen) Config {
	return Config{
		XunleiFlavor: "ugreen", UgreenBaseURL: fx.base(), UgreenRawKey: "test-key",
		UgreenDeviceSpace: "DEVICESPACE:1000", XunleiHTTPTimeout: 2 * time.Second,
	}
}

func TestUgreenClientFlow(t *testing.T) {
	fx := newFakeUgreen(t)
	c := NewUgreenClient(ugTestConfig(fx))
	ctx := context.Background()

	dev, err := c.Device(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !dev.LoggedIn || !dev.Online || dev.Version != "3.23.7" || dev.ID != fx.target {
		t.Errorf("unexpected device: %+v", dev)
	}
	dirs, _, err := c.Directories(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || dirs[0].ID != "folder-thunder" || dirs[0].DisplayPath != "/volume1/迅雷下载" || !dirs[0].Writable {
		t.Fatalf("unexpected default directory: %+v", dirs)
	}
	res, err := c.Resolve(ctx, "magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Resources) != 1 || res.Resources[0].Name != "庆余年 第03集 4K" || len(res.Resources[0].Resources) != 2 {
		t.Fatalf("unexpected resolution: %+v", res)
	}
	task, err := c.CreateTask(ctx, "key-1", "magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&dn=x", "/whatever", "")
	if err != nil {
		t.Fatal(err)
	}
	if task.ID == "" || task.Name != "庆余年 第03集 4K" || task.Status != "pending" {
		t.Errorf("unexpected created task: %+v", task)
	}
	if len(fx.createBodies) != 1 {
		t.Fatalf("create calls = %d", len(fx.createBodies))
	}
	body := fx.createBodies[0]
	params, _ := body["params"].(map[string]any)
	if body["type"] != "user#download-url" || body["space"] != fx.target || body["file_size"] != "2147483648" {
		t.Errorf("unexpected create body: %+v", body)
	}
	if params["target"] != fx.target || params["parent_folder_id"] != "folder-thunder" || params["parent_folder_path"] != "/volume1/迅雷下载/" || params["total_file_count"] != "2" {
		t.Errorf("unexpected task params: %+v", params)
	}
	if params["file_id"] != "res-0" {
		t.Errorf("task params.file_id = %v, want resolved resource id res-0", params["file_id"])
	}
	if _, has := params["sub_file_index"]; has {
		t.Errorf("sub_file_index must be omitted so all files are selected: %+v", params)
	}
	// Idempotent replay with the same key must not create a second task.
	if _, err := c.CreateTask(ctx, "key-1", "magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "", ""); err != nil {
		t.Fatal(err)
	}
	if len(fx.createBodies) != 1 {
		t.Errorf("idempotent replay created another task: %d", len(fx.createBodies))
	}
	// Poll twice: running with speed, then complete.
	got, err := c.Task(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.SpeedBytesPerSecond != 2*1024*1024 || got.Progress == nil || *got.Progress != 0 {
		t.Errorf("unexpected first poll: %+v", got)
	}
	got, err = c.Task(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "complete" || got.Progress == nil || *got.Progress != 100 || got.DownloadedBytes == nil || *got.DownloadedBytes != 2147483648 {
		t.Errorf("unexpected complete poll: %+v", got)
	}
	if err := c.DeleteTaskFiles(ctx, "del-1", task.ID); err != nil {
		t.Fatal(err)
	}
	if len(fx.deletedIDs) != 1 || fx.deletedIDs[0] != task.ID {
		t.Errorf("deleted ids = %v", fx.deletedIDs)
	}
	if _, err := c.Task(ctx, task.ID); err != errTaskNotFound {
		t.Errorf("expected errTaskNotFound after delete, got %v", err)
	}
}

func TestUgreenPreferredDirectoryOverride(t *testing.T) {
	fx := newFakeUgreen(t)
	cfg := ugTestConfig(fx)
	cfg.DefaultDir = "/home/tester"
	c := NewUgreenClient(cfg)
	dirs, _, err := c.Directories(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || dirs[0].ID != "folder-home" || dirs[0].DisplayPath != "/home/tester" {
		t.Errorf("preferred dir not honored: %+v", dirs)
	}
}

func TestUgreenTokenRefresh(t *testing.T) {
	fx := newFakeUgreen(t)
	c := NewUgreenClient(ugTestConfig(fx))
	if _, err := c.Device(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fx.rawFetches != 1 {
		t.Fatalf("raw fetches = %d, want 1", fx.rawFetches)
	}
	// Expire TOKEN-ONE on the gateway; the next call must refetch and retry.
	fx.mu.Lock()
	fx.currentToken = "TOKEN-TWO"
	fx.mu.Unlock()
	dirs, _, err := c.Directories(context.Background(), "")
	if err != nil {
		t.Fatalf("call after token rotation failed: %v", err)
	}
	if len(dirs) != 1 {
		t.Fatalf("unexpected dirs after refresh: %+v", dirs)
	}
	fx.mu.Lock()
	fetches := fx.rawFetches
	fx.mu.Unlock()
	if fetches != 2 {
		t.Errorf("raw fetches = %d, want 2 after refresh", fetches)
	}
}

func TestUgreenBadRawKeyFailsCleanly(t *testing.T) {
	fx := newFakeUgreen(t)
	cfg := ugTestConfig(fx)
	cfg.UgreenRawKey = "wrong"
	c := NewUgreenClient(cfg)
	_, err := c.Device(context.Background())
	if err == nil {
		t.Fatal("expected error with wrong raw key")
	}
	if !strings.Contains(err.Error(), "token page returned HTTP 403") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestUgreenOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"http://192.168.1.10:9999/ugreen/v1/thunder":     "http://192.168.1.10:9999/",
		"http://192.168.1.10:9999/ugreen/v1/thunder/raw": "http://192.168.1.10:9999/",
		"https://nas.example:9443/x/y":                   "https://nas.example:9443/",
	} {
		if got := UgreenOrigin(in); got != want {
			t.Errorf("UgreenOrigin(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUgreenActiveDownloadCount(t *testing.T) {
	fx := newFakeUgreen(t)
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("active-%d", i)
		fx.tasks[id] = &fakeUGTask{ID: id, Name: "下载中", Speed: 1024 * 1024, CompleteAfter: 1000}
	}
	c := NewUgreenClient(ugTestConfig(fx))
	n, err := c.ActiveDownloadCount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("ActiveDownloadCount = %d, want 5", n)
	}
}
