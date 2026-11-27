package logging

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSessionModes(t *testing.T) {
	for _, level := range []string{"INFO", "DEBUG", "OFF"} {
		t.Run(level, func(t *testing.T) {
			runtimeDir := filepath.Join(t.TempDir(), ".runtime")
			s, err := Open(runtimeDir, level)
			if err != nil {
				t.Fatal(err)
			}
			s.Logger.Printf(slog.LevelInfo, "App", "started")
			s.Logger.Printf(slog.LevelDebug, "API", "debug message")
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if level == "OFF" {
				if _, err := os.Stat(runtimeDir); !os.IsNotExist(err) {
					t.Fatalf("log disabled: %v", err)
				}
				return
			}
			data, err := os.ReadFile(s.Path)
			if err != nil {
				t.Fatal(err)
			}
			if !regexp.MustCompile(`^\[\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}\] INFO \[App\] started\n`).Match(data) ||
				strings.Contains(string(data), "DEBUG [API] debug message") != (level == "DEBUG") {
				t.Fatalf("session format: %s", data)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(s.Path), ".closed")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRetention(t *testing.T) {
	runtimeDir := filepath.Join(t.TempDir(), ".runtime")
	logs := filepath.Join(runtimeDir, "logs")
	var dirs []string
	for i := range 14 {
		path := filepath.Join(logs, fmt.Sprintf("session-20000101T000000000000Z-%06d", i))
		dirs = append(dirs, path)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		files := []string{"app.log"}
		if i != 0 {
			files = append(files, ".closed")
		}
		if i == 1 {
			files = append(files, "unrelated.txt")
		}
		for _, file := range files {
			if err := os.WriteFile(filepath.Join(path, file), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	s, err := Open(runtimeDir, "INFO")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, path := range dirs {
		_, err := os.Stat(filepath.Join(path, "app.log"))
		if i >= 2 && i < 5 {
			if !os.IsNotExist(err) {
				t.Fatalf("old closed session %d: %v", i, err)
			}
		} else if err != nil {
			t.Fatalf("protected session %d: %v", i, err)
		}
	}
}

func TestLinkedRuntimeRejected(t *testing.T) {
	other := t.TempDir()
	path := filepath.Join(t.TempDir(), ".runtime")
	if err := os.Symlink(other, path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	s, err := Open(path, "DEBUG")
	if err == nil {
		t.Fatal("followed linked runtime directory")
	}
	s.Close()
	if _, err := os.Stat(filepath.Join(other, "logs")); !os.IsNotExist(err) {
		t.Fatalf("modified link target: %v", err)
	}
}
