package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

type ServerOptions struct {
	// ForceTCP uses 127.0.0.1:0 with a Bearer token even on Unix (useful for
	// environments with short socket path limits or cross-platform tests).
	ForceTCP bool
}

type Server struct {
	paths    workspace.Paths
	service  *Service
	broker   *Broker
	http     *http.Server
	listener net.Listener
	info     EndpointInfo
}

// EndpointPath returns the discovery file clients read to connect to the live daemon.
func EndpointPath(p workspace.Paths) string {
	return filepath.Join(p.State(), "api.json")
}

// SocketPath returns the Unix domain socket path for a workspace.
func SocketPath(p workspace.Paths) string {
	return filepath.Join(p.State(), "api.sock")
}

func Start(paths workspace.Paths, broker *Broker, opts ...ServerOptions) (*Server, error) {
	if err := paths.Ensure(); err != nil {
		return nil, err
	}
	var opt ServerOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	token := randomHex(24)
	useUnix := runtime.GOOS != "windows" && !opt.ForceTCP
	sock := SocketPath(paths)
	if useUnix && len(sock) >= 100 {
		// Fall back to authenticated loopback TCP when deep paths exceed Unix sun_path limit.
		useUnix = false
	}

	var ln net.Listener
	var err error
	info := EndpointInfo{
		ProtocolVersion: ProtocolVersion,
		PID:             os.Getpid(),
		Token:           token,
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if useUnix {
		_ = os.Remove(sock)
		ln, err = net.Listen("unix", sock)
		if err == nil {
			_ = os.Chmod(sock, 0600)
			info.Transport = "unix"
			info.Socket = sock
		} else {
			// Fall back to authenticated loopback TCP on filesystems that do not support Unix sockets.
			useUnix = false
		}
	}
	if !useUnix {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("listen loopback tcp: %w", err)
		}
		info.Transport = "tcp"
		info.URL = "http://" + ln.Addr().String()
	}

	svc := NewService(paths, broker)
	s := &Server{
		paths:    paths,
		service:  svc,
		broker:   broker,
		listener: ln,
		info:     info,
	}
	s.http = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	if err := workspace.AtomicWrite(EndpointPath(paths), append(raw, '\n'), 0600); err != nil {
		_ = ln.Close()
		if useUnix {
			_ = os.Remove(sock)
		}
		return nil, err
	}
	go func() {
		_ = s.http.Serve(ln)
	}()
	return s, nil
}

func (s *Server) Endpoint() EndpointInfo { return s.info }

func (s *Server) Close(ctx context.Context) error {
	_ = os.Remove(EndpointPath(s.paths))
	err := s.http.Shutdown(ctx)
	if s.info.Transport == "unix" && s.info.Socket != "" {
		_ = os.Remove(s.info.Socket)
	}
	return err
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/workspace", s.handleWorkspace)
	mux.HandleFunc("GET /v1/projects", s.handleProjects)
	mux.HandleFunc("GET /v1/tasks", s.handleListTasks)
	mux.HandleFunc("POST /v1/tasks", s.handleSubmitTask)
	mux.HandleFunc("GET /v1/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("GET /v1/tasks/{id}/receipt", s.handleGetReceipt)
	mux.HandleFunc("GET /v1/tasks/{id}/progress", s.handleGetProgress)
	mux.HandleFunc("POST /v1/tasks/{id}/replies", s.handleSubmitReply)
	mux.HandleFunc("POST /v1/tasks/{id}/actions", s.handleAction)
	mux.HandleFunc("POST /v1/tasks/{id}/attachments", s.handleTaskAttachment)
	mux.HandleFunc("POST /v1/attachments", s.handleDraftAttachment)
	mux.HandleFunc("POST /v1/links/resolve", s.handleResolveLink)
	mux.HandleFunc("GET /v1/search", s.handleSearch)
	mux.HandleFunc("GET /v1/events", s.handleEvents)
	return s.authMiddleware(mux)
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.info.Token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.info.Token)) != 1 {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleWorkspace(w http.ResponseWriter, _ *http.Request) {
	info, err := s.service.Workspace()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleProjects(w http.ResponseWriter, _ *http.Request) {
	projects, err := s.service.ListProjects()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.service.ListTasks(r.URL.Query().Get("status"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	task, err := s.service.GetTask(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleGetReceipt(w http.ResponseWriter, r *http.Request) {
	view, err := s.service.GetReceipt(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleGetProgress(w http.ResponseWriter, r *http.Request) {
	tail := 200
	if raw := r.URL.Query().Get("tail"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			tail = n
		}
	}
	view, err := s.service.GetProgress(r.PathValue("id"), tail)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSubmitTask(w http.ResponseWriter, r *http.Request) {
	var req SubmitTaskRequest
	if err := decodeJSON(r, &req, maxAttachmentBytes+maxReplyBytes); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.service.SubmitTask(req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleSubmitReply(w http.ResponseWriter, r *http.Request) {
	var req SubmitReplyRequest
	if err := decodeJSON(r, &req, maxReplyBytes+4096); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.service.SubmitReply(r.PathValue("id"), req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	var req ActionRequest
	if err := decodeJSON(r, &req, 64*1024); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.service.PerformAction(r.PathValue("id"), req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleTaskAttachment(w http.ResponseWriter, r *http.Request) {
	var req AttachmentInput
	if err := decodeJSON(r, &req, (maxAttachmentBytes*4)/3+65536); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.service.CreateAttachment(r.PathValue("id"), req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleDraftAttachment(w http.ResponseWriter, r *http.Request) {
	var req AttachmentInput
	if err := decodeJSON(r, &req, (maxAttachmentBytes*4)/3+65536); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.service.CreateAttachment("new", req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleResolveLink(w http.ResponseWriter, r *http.Request) {
	var req ResolveLinkRequest
	if err := decodeJSON(r, &req, 64*1024); err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.service.ResolveLink(req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	matches, err := s.service.Search(r.URL.Query().Get("q"), r.URL.Query().Get("project"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Subscribe before flushing workspace.ready so clients cannot emit or miss
	// events in the race window right after observing workspace.ready.
	ch := s.broker.Subscribe(r.Context())

	ready, _ := json.Marshal(Event{
		Type:      "workspace.ready",
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	})
	fmt.Fprintf(w, "event: workspace.ready\ndata: %s\n\n", ready)
	flusher.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, payload)
			flusher.Flush()
		}
	}
}

func decodeJSON(r *http.Request, dst any, maxBytes int64) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBytes))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
	case errors.Is(err, ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}
