package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed web
var webFiles embed.FS

// Server wires the browser API to the search engine and job manager.
type Server struct {
	cfg     Config
	x       XunleiBackend
	search  *SearchEngine
	jobs    *JobManager
	follows *FollowManager
	mux     *http.ServeMux
	static  http.Handler
}

func NewServer(cfg Config, x XunleiBackend, search *SearchEngine, jobs *JobManager, follows *FollowManager) (*Server, error) {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, x: x, search: search, jobs: jobs, follows: follows, mux: http.NewServeMux(), static: http.FileServer(http.FS(sub))}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("GET /api/search", s.handleSearch)
	s.mux.HandleFunc("POST /api/jobs", s.handleCreateJob)
	s.mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	s.mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	s.mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)
	s.mux.HandleFunc("GET /api/follows", s.handleListFollows)
	s.mux.HandleFunc("POST /api/follows", s.handleCreateFollow)
	s.mux.HandleFunc("POST /api/follows/{id}/search", s.handleSearchFollow)
	s.mux.HandleFunc("POST /api/follows/{id}/episodes/{key}/download", s.handleDownloadEpisode)
	s.mux.HandleFunc("DELETE /api/follows/{id}", s.handleDeleteFollow)
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "接口不存在")
	})
	s.mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'self'")
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("http handler panic", "panic", rec, "path", r.URL.Path)
			writeError(w, http.StatusInternalServerError, "internal", "服务内部出错了，请稍后再试")
		}
	}()
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	clean := path.Clean("/" + r.URL.Path)
	if clean == "/" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		ext := path.Ext(clean)
		if ct := mime.TypeByExtension(ext); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	if clean != "/" {
		// Only serve files that exist; avoid the FileServer redirect for /index.html.
		f, err := webFiles.Open("web" + clean)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_ = f.Close()
	}
	s.static.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	status := AppStatus{
		OK: true, AdminPort: s.cfg.AdminPort, AdminURL: s.cfg.AdminURL, DefaultDir: s.cfg.DefaultDir,
		MinSpeedKBps: s.cfg.MinSpeedKBps, SpeedGraceSec: int(s.cfg.SpeedGrace.Seconds()),
		MaxAttempts: s.cfg.MaxAttempts, ActiveJobs: s.jobs.ActiveCount(), Version: s.cfg.Version,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	dev, err := s.x.Device(ctx)
	if err != nil {
		slog.Warn("xunlei status check failed", "error", err.Error())
		status.Xunlei.Connected = false
		status.Xunlei.Error = friendlyDeviceError(err)
	} else {
		status.Xunlei.Connected = true
		status.Xunlei.LoggedIn = dev.LoggedIn
		status.Xunlei.Online = dev.Online
		status.Xunlei.Version = dev.Version
	}
	writeJSON(w, http.StatusOK, status)
}

func friendlyDeviceError(err error) string {
	var xe *XunleiError
	if errors.As(err, &xe) {
		if xe.Status == http.StatusUnauthorized {
			return "下载服务认证失败"
		}
		return "下载服务返回异常"
	}
	var ue *UgreenError
	if errors.As(err, &ue) {
		return "NAS 上的迅雷返回异常"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "下载服务响应超时"
	}
	return "连接不上 NAS 上的迅雷"
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	resp, err := s.search.Search(r.Context(), q)
	if err != nil {
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var body struct {
		SearchID    string `json:"search_id"`
		CandidateID string `json:"candidate_id"`
		Auto        bool   `json:"auto"`
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", "请求内容不正确")
		return
	}
	if strings.TrimSpace(body.SearchID) == "" {
		writeError(w, http.StatusBadRequest, "search_required", "请先搜索电影")
		return
	}
	if !body.Auto && strings.TrimSpace(body.CandidateID) == "" {
		writeError(w, http.StatusBadRequest, "candidate_required", "请选择一个要下载的版本")
		return
	}
	job, err := s.jobs.CreateJob(body.SearchID, strings.TrimSpace(body.CandidateID), body.Auto)
	if err != nil {
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"jobs": s.jobs.ListJobs()})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	job, ok := s.jobs.GetJob(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job_not_found", "找不到这个下载任务")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.jobs.CancelJob(r.PathValue("id"))
	if err != nil {
		var se *SelectionError
		if errors.As(err, &se) && se.Code == "job_finished" {
			// Cancelling an already finished job is a harmless no-op for the UI.
			writeJSON(w, http.StatusOK, job)
			return
		}
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleListFollows(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"follows": s.follows.ListFollows()})
}

func (s *Server) handleCreateFollow(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var body struct {
		Name  string `json:"name"`
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", "请求内容不正确")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = body.Query
	}
	view, err := s.follows.AddFollow(name)
	if err != nil {
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

// handleSearchFollow is the manual "查找新集" button. It performs one search
// and returns the episodes found; it never starts a download.
func (s *Server) handleSearchFollow(w http.ResponseWriter, r *http.Request) {
	view, err := s.follows.SearchFollow(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// handleDownloadEpisode is the manual download button for one episode.
func (s *Server) handleDownloadEpisode(w http.ResponseWriter, r *http.Request) {
	job, view, err := s.follows.DownloadEpisode(r.Context(), r.PathValue("id"), r.PathValue("key"))
	if err != nil {
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"job": job, "follow": view})
}

func (s *Server) handleDeleteFollow(w http.ResponseWriter, r *http.Request) {
	if err := s.follows.RemoveFollow(r.PathValue("id")); err != nil {
		writeSelectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeSelectionError(w http.ResponseWriter, err error) {
	var se *SelectionError
	if errors.As(err, &se) {
		writeError(w, se.Status, se.Code, se.Message)
		return
	}
	slog.Error("request failed", "error", err.Error())
	writeError(w, http.StatusInternalServerError, "internal", "服务暂时不可用，请稍后再试")
}
