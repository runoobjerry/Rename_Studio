// Package httpapi serves the local HTTP API, CORS handling, request validation,
// and OAuth callback page.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type storageService interface {
	ProviderDefinitions() []storage.ProviderInfo
	ListConnections() []storage.StorageInfo
	Create(req storage.CreateRequest) (storage.StorageInfo, error)
	Info(storageID string) (storage.StorageInfo, error)
	Update(storageID string, req storage.UpdateRequest) (storage.StorageInfo, error)
	Delete(storageID string) error
	AppSettings() storage.AppSettings
	UpdateAppSettings(patch storage.AppSettingsPatch) (storage.AppSettings, error)
	Reset() (storage.AppSettings, error)
	AuthStatus(storageID string) (storage.AuthorizationStatus, error)
	StartAuthorization(storageID, redirectURI string) (storage.AuthorizationStart, error)
	FinishAuthorization(ctx context.Context, code, state, oauthError string) (string, error)
	DisconnectAuthorization(storageID string) error
}

type directoryService interface {
	ListDirectory(ctx context.Context, storageID string, loc storage.Location, opts directory.ListOptions) (storage.DirectoryListing, error)
}

type folderPickerService interface {
	PickDraft(ctx context.Context) (folderpicker.PickResponse, error)
	PickConnection(ctx context.Context, storageID string) (folderpicker.PickResponse, error)
}

type ruleCatalog interface {
	Definitions() []rules.Definition
}

type previewStore interface {
	Release(previewID, storageID string)
}

type previewService interface {
	Preview(ctx context.Context, req rename.PreviewRequest) (rename.PreviewResponse, error)
}

type executeService interface {
	Execute(ctx context.Context, previewID string) (rename.ExecuteResponse, error)
	Progress(previewID string) (rename.Progress, error)
}

type singleRenameService interface {
	Execute(ctx context.Context, storageID string, req rename.SingleExecuteRequest) (rename.SingleExecuteResponse, error)
}

// RenameServices groups the rename business ports wired into the HTTP server.
type RenameServices struct {
	Store   previewStore
	Preview previewService
	Execute executeService
	Single  singleRenameService
}

type healthResponse struct {
	Status string `json:"status"`
}

const defaultRedirectURI = "http://localhost:8000/auth/storage/callback"

type response struct {
	status int
	body   any
}

type htmlResponse struct {
	status int
	body   []byte
	code   fault.Code
}

type endpoint func(*http.Request) (any, error)

type methods map[string]endpoint

// Option configures optional Server settings.
type Option func(*Server)

// WithRedirectURI sets the OAuth redirect URI returned by /storages/{storage_id}/auth/start.
func WithRedirectURI(uri string) Option {
	return func(s *Server) {
		if uri != "" {
			s.redirectURI = uri
		}
	}
}

// Server dispatches HTTP API endpoints on both root and /api paths.
type Server struct {
	mux          *http.ServeMux
	origin       string
	redirectURI  string
	staticFS     fs.FS
	instanceID   string
	version      string
	storages     storageService
	directories  directoryService
	rules        ruleCatalog
	folderPicker folderPickerService
	rename       RenameServices
	logger       *logging.Logger
}

// New constructs a Server wired to the provided application services.
func New(origin string, storages storageService, directories directoryService, ruleRegistry ruleCatalog, folderPicker folderPickerService, renameServices RenameServices, logger *logging.Logger, opts ...Option) *Server {
	if logger == nil {
		logger = logging.New(io.Discard, false)
	}
	s := &Server{
		mux:          http.NewServeMux(),
		origin:       origin,
		redirectURI:  defaultRedirectURI,
		storages:     storages,
		directories:  directories,
		rules:        ruleRegistry,
		folderPicker: folderPicker,
		rename:       renameServices,
		logger:       logger,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.route("/health", methods{"GET": s.health})
	s.route("/storage-providers", methods{"GET": s.listProviders})
	s.route("/rules", methods{"GET": s.listRules})
	s.route("/storages", methods{
		"GET":  s.listStorages,
		"POST": s.createStorage,
	})
	s.route("/storages/{storage_id}", methods{
		"GET":    s.getStorage,
		"PUT":    s.updateStorage,
		"DELETE": s.deleteStorage,
	})
	s.route("/storages/{storage_id}/auth/status", methods{
		"GET": s.getAuthStatus,
	})
	s.route("/storages/{storage_id}/auth/start", methods{
		"POST": s.startAuth,
	})
	s.route("/storages/{storage_id}/auth/session", methods{
		"DELETE": s.disconnectAuth,
	})
	s.route("/auth/storage/callback", methods{
		"GET": s.authCallback,
	})
	s.route("/storages/{storage_id}/files/list", methods{
		"POST": s.listFiles,
	})
	s.route("/storages/{storage_id}/rename/preview", methods{
		"POST": s.createPreview,
	})
	s.route("/storages/{storage_id}/rename/previews/{preview_id}", methods{
		"DELETE": s.releasePreview,
	})
	s.route("/storages/{storage_id}/rename/single/execute", methods{
		"POST": s.executeSingleRename,
	})
	s.route("/rename/execute", methods{
		"POST": s.executeRename,
	})
	s.route("/rename/progress/{preview_id}", methods{
		"GET": s.getRenameProgress,
	})
	s.route("/storages/{storage_id}/local/pick", methods{
		"POST": s.pickStorageFolder,
	})
	s.route("/local/folder-picker", methods{
		"POST": s.pickLocalFolderDraft,
	})
	s.route("/app-settings", methods{
		"GET":   s.getAppSettings,
		"PATCH": s.patchAppSettings,
	})
	s.route("/app-settings/factory-reset", methods{
		"POST": s.factoryReset,
	})
	return s
}

func (s *Server) health(*http.Request) (any, error) {
	return healthResponse{Status: "ok"}, nil
}

func (s *Server) listProviders(*http.Request) (any, error) {
	return s.storages.ProviderDefinitions(), nil
}

func (s *Server) listRules(*http.Request) (any, error) {
	return s.rules.Definitions(), nil
}

type requestKey struct{}

type requestLog struct {
	id, route, exceptionType, stack string
	status                          int
	code                            fault.Code
}

func (s *Server) route(path string, handlers methods) {
	allow := strings.Join(slices.Sorted(maps.Keys(handlers)), ", ")
	dispatch := func(w http.ResponseWriter, r *http.Request) {
		event := r.Context().Value(requestKey{}).(*requestLog)
		event.route = path
		handle, ok := handlers[r.Method]
		if !ok {
			w.Header().Set("Allow", allow)
			event.status = http.StatusMethodNotAllowed
			writeJSON(w, r.Method, event.status, []byte(`{"detail":"Method Not Allowed"}`))
			return
		}
		result, err := handle(r)
		if err != nil {
			if r.Context().Err() != nil && errors.Is(err, context.Canceled) {
				event.status = 499
				w.WriteHeader(event.status)
				return
			}
			s.writeError(w, r.Method, event, err)
			return
		}
		if htmlResp, ok := result.(htmlResponse); ok {
			event.status = htmlResp.status
			event.code = htmlResp.code
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(htmlResp.status)
			if r.Method != http.MethodHead {
				_, _ = w.Write(htmlResp.body)
			}
			return
		}
		status := http.StatusOK
		body := result
		if resp, ok := result.(response); ok {
			status = resp.status
			body = resp.body
		}
		if status == http.StatusNoContent {
			event.status = http.StatusNoContent
			w.WriteHeader(http.StatusNoContent)
			return
		}
		data, err := json.Marshal(body)
		if err != nil {
			s.writeError(w, r.Method, event, err)
			return
		}
		event.status = status
		if path == "/health" && status == http.StatusOK && s.instanceID != "" && s.version != "" {
			w.Header().Set("X-Rename-Studio-Version", s.version)
		}
		writeJSON(w, r.Method, event.status, data)
	}
	s.mux.HandleFunc(path, dispatch)
	s.mux.HandleFunc("/api"+path, dispatch)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	event := &requestLog{id: requestID(r.Header.Get("X-Request-ID")), route: "unmatched"}
	r = r.WithContext(context.WithValue(r.Context(), requestKey{}, event))
	w.Header().Set("X-Request-ID", event.id)
	if s.instanceID != "" {
		w.Header().Set("X-Rename-Studio-Instance", s.instanceID)
	}
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			event.exceptionType = fmt.Sprintf("%T", p)
			if s.logger.Debug {
				event.stack = appFrames()
			}
			if event.status != 0 {
				panic(http.ErrAbortHandler) // Headers have already been sent.
			}
			s.writeError(w, r.Method, event, nil)
		}
		s.logRequest(r.Method, event, time.Since(start))
	}()
	if status, handled := cors(w, r, s.origin); handled {
		event.status = status
		return
	}

	escaped := r.URL.EscapedPath()
	// Probe with Handler first so unmatched paths skip ServeMux's plain-text 404,
	// then dispatch via ServeHTTP so Go 1.22+ path wildcards populate r.PathValue.
	if _, pattern := s.mux.Handler(r); pattern != "" && path.Clean(escaped) == escaped {
		s.mux.ServeHTTP(w, r)
		return
	}
	// Redirect a trailing slash only if the canonical route is registered.
	if trimmed, slash := strings.CutSuffix(escaped, "/"); slash && trimmed != "" && path.Clean(trimmed) == trimmed {
		target := *r.URL
		target.Path, target.RawPath = strings.TrimSuffix(target.Path, "/"), trimmed
		probe := *r
		probe.URL = &target
		if _, matched := s.mux.Handler(&probe); matched != "" {
			target.Scheme, target.Host = "http", r.Host
			event.status = http.StatusTemporaryRedirect
			w.Header().Set("Location", target.String())
			w.WriteHeader(event.status)
			return
		}
	}
	if s.serveStatic(w, r, event) {
		return
	}
	event.status = http.StatusNotFound
	writeJSON(w, r.Method, event.status, []byte(`{"detail":"Not Found"}`))
}

func (s *Server) writeError(w http.ResponseWriter, method string, event *requestLog, err error) {
	status, response := encodeError(err, event.id)
	data, marshalErr := json.Marshal(response)
	if marshalErr != nil {
		err = marshalErr
		status, response = encodeError(nil, event.id)
		data, _ = json.Marshal(response)
	}
	if status == http.StatusInternalServerError && event.exceptionType == "" {
		event.exceptionType = fmt.Sprintf("%T", err)
	}
	event.status, event.code = status, response.Error.Code
	writeJSON(w, method, status, data)
}

func writeJSON(w http.ResponseWriter, method string, status int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *Server) logRequest(method string, event *requestLog, elapsed time.Duration) {
	level, message := slog.LevelDebug, "HTTP request completed"
	switch {
	case event.exceptionType != "":
		level, message = slog.LevelError, "Unhandled HTTP request error"
	case event.status >= 400:
		level, message = slog.LevelWarn, "HTTP request failed"
	case event.route == "/health" || event.route == "unmatched":
		return
	case elapsed >= time.Second:
		level = slog.LevelInfo
	case !s.logger.Debug:
		return
	}
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		method = "OTHER"
	}
	fields := fmt.Sprintf("method=%s route=%s status=%d duration_ms=%.2f", method, event.route, event.status, float64(elapsed)/float64(time.Millisecond))
	if event.code != "" {
		fields += " error_code=" + string(event.code)
	}
	if s.logger.Debug {
		fields += " request_id=" + event.id
	}
	if event.exceptionType != "" {
		fields += " exception_type=" + event.exceptionType
	}
	if event.stack != "" {
		fields += " error_stack=" + event.stack
	}
	s.logger.Printf(level, "API", "%s %s", message, fields)
}

// Keep application function names and line numbers only. A raw Go stack
// contains absolute paths and may include function arguments.
func appFrames() string {
	var pcs [32]uintptr
	n := runtime.Callers(3, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	var locations []string
	for {
		frame, more := frames.Next()
		if name, ok := strings.CutPrefix(frame.Function, "github.com/runoobjerry/Rename_Studio_Go/backend/"); ok {
			locations = append(locations, name+":"+strconv.Itoa(frame.Line))
		}
		if !more {
			break
		}
	}
	return strings.Join(locations, ",")
}
