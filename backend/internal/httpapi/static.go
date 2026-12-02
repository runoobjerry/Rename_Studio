package httpapi

import (
	"bytes"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// WithStaticFS mounts a built WebUI filesystem (such as embedded frontend/dist)
// on non-API routes, serving / and /index.html without redirecting.
func WithStaticFS(fsys fs.FS) Option {
	return func(s *Server) {
		s.staticFS = fsys
	}
}

// WithInstanceMetadata attaches instance identity and version headers for
// single-instance launcher probing.
func WithInstanceMetadata(instanceID, version string) Option {
	return func(s *Server) {
		s.instanceID = instanceID
		s.version = version
	}
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, event *requestLog) bool {
	if s.staticFS == nil {
		return false
	}
	escaped := r.URL.EscapedPath()
	if escaped == "/api" || strings.HasPrefix(escaped, "/api/") || path.Clean(escaped) != escaped {
		return false
	}
	rel := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if rel == "" {
		rel = "index.html"
	}
	info, err := fs.Stat(s.staticFS, rel)
	if err != nil || info.IsDir() {
		return false
	}
	event.route = "static"
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		event.status = http.StatusMethodNotAllowed
		writeJSON(w, r.Method, event.status, []byte(`{"detail":"Method Not Allowed"}`))
		return true
	}
	f, err := s.staticFS.Open(rel)
	if err != nil {
		event.status = http.StatusNotFound
		writeJSON(w, r.Method, event.status, []byte(`{"detail":"Not Found"}`))
		return true
	}
	defer func() { _ = f.Close() }()

	var rs io.ReadSeeker
	if seeker, ok := f.(io.ReadSeeker); ok {
		rs = seeker
	} else {
		data, readErr := io.ReadAll(f)
		if readErr != nil {
			s.writeError(w, r.Method, event, readErr)
			return true
		}
		rs = bytes.NewReader(data)
	}

	if ct := staticContentType(rel); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if rel == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	http.ServeContent(rec, r, path.Base(rel), info.ModTime(), rs)
	event.status = rec.status
	return true
}

func staticContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".txt":
		return "text/plain; charset=utf-8"
	default:
		return mime.TypeByExtension(path.Ext(name))
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.wroteHeader = true
	}
	return r.ResponseWriter.Write(p)
}
