package logging

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Logger struct {
	out   *log.Logger
	Debug bool
}

func New(w io.Writer, debug bool) *Logger {
	return &Logger{out: log.New(w, "", 0), Debug: debug}
}

// The format and arguments are selected by the caller. Never pass raw
// request data, credentials, filesystem paths or exception messages.
func (l *Logger) Printf(level slog.Level, module, format string, args ...any) {
	if level < slog.LevelInfo && !l.Debug {
		return
	}
	name := level.String()
	if level == slog.LevelWarn {
		name = "WARNING"
	}
	l.out.Printf("[%s] %s [%s] %s", time.Now().Format("2006-01-02 15:04:05.000"), name, module, fmt.Sprintf(format, args...))
}

type Session struct {
	Logger *Logger
	dir    *os.Root
	file   *os.File
	Path   string
}

func Open(runtimeDir, level string) (*Session, error) {
	s := &Session{Logger: New(io.Discard, level == "DEBUG")}
	if level == "OFF" {
		return s, nil
	}
	// Root all later operations in these directory handles. Never traverse a
	// linked runtime/logs directory or recursively remove a session.
	parent, err := os.OpenRoot(filepath.Dir(runtimeDir))
	if err != nil {
		return s, err
	}
	defer parent.Close()
	runtime, err := openDir(parent, filepath.Base(runtimeDir))
	if err != nil {
		return s, err
	}
	defer runtime.Close()
	root, err := openDir(runtime, "logs")
	if err != nil {
		return s, err
	}
	defer root.Close()
	var suffix [3]byte
	rand.Read(suffix[:])
	stamp := strings.Replace(time.Now().UTC().Format("20060102T150405.000000Z"), ".", "", 1)
	name := fmt.Sprintf("session-%s-%x", stamp, suffix)
	if err := root.Mkdir(name, 0700); err != nil {
		return s, err
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return s, err
	}
	s.dir = dir
	s.file, err = dir.OpenFile("app.log", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return s, err
	}
	s.Path = filepath.Join(runtimeDir, "logs", name, "app.log")
	s.Logger = New(s.file, level == "DEBUG")
	prune(root, name)
	return s, nil
}

var sessionName = regexp.MustCompile(`^session-[0-9]{8}T[0-9]{12}Z-([a-zA-Z0-9]{6}|[0-9a-f]{32})$`)

func openDir(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || isLink(info) {
		return nil, errors.New("log directory is a link or not a directory")
	}
	return parent.OpenRoot(name)
}

func prune(root *os.Root, current string) {
	var sessions []string
	children, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, item := range children {
		name := item.Name()
		info, err := item.Info()
		if err == nil && name != current && sessionName.MatchString(name) && info.IsDir() && !isLink(info) {
			sessions = append(sessions, name)
		}
	}
	slices.Sort(sessions)
	// Keep this session and the nine newest other sessions.
	for _, name := range sessions[:max(0, len(sessions)-9)] {
		if pruneClosed(root, name) {
			_ = root.Remove(name)
		}
	}
}

func pruneClosed(root *os.Root, name string) bool {
	dir, err := root.OpenRoot(name)
	if err != nil {
		return false
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return false
	}
	closed := false
	for _, entry := range entries {
		switch entry.Name() {
		case ".closed":
			closed = true
		case "app.log", "launcher.log":
		default:
			return false
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || isLink(info) {
			return false
		}
	}
	if !closed {
		return false
	}
	for _, entry := range entries {
		if err := dir.Remove(entry.Name()); err != nil {
			return false
		}
	}
	return true
}

func (s *Session) Close() error {
	if s.dir == nil {
		return nil
	}
	var err error
	if s.file != nil {
		err = s.file.Close()
	}
	marker, markerErr := s.dir.OpenFile(".closed", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if markerErr == nil {
		markerErr = marker.Close()
	}
	return errors.Join(err, markerErr, s.dir.Close())
}
