// Package folderpicker coordinates native OS directory selection with storage connection revisions.
package folderpicker

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const dialogTitle = "选择本地根文件夹"

// PickResponse is the HTTP response shape for local folder picker endpoints.
type PickResponse struct {
	RootPath string `json:"root_path"`
	Selected bool   `json:"selected"`
}

// ChooseFunc opens the backend host's native directory chooser starting at initialDir.
// Returns (selectedPath, true, nil) when a folder is chosen, ("", false, nil) when canceled,
// or a domain error when the picker is unavailable or fails.
type ChooseFunc func(ctx context.Context, initialDir string) (selected string, ok bool, err error)

type connectionManager interface {
	EnsureMutable(storageID string) error
	Record(storageID string) (storage.Record, error)
	ProviderDefinition(storageID string) (storage.ProviderDefinition, error)
	Revision(storageID string) (int, error)
	Update(storageID string, req storage.UpdateRequest) (storage.StorageInfo, error)
}

// Service implements the draft and connection-bound local directory picker use cases.
type Service struct {
	manager     connectionManager
	defaultRoot string
	choose      ChooseFunc
}

// NewService constructs a folder picker Service. When choose is nil, it uses the host OS chooser.
func NewService(manager connectionManager, defaultRoot string, choose ChooseFunc) *Service {
	if choose == nil {
		choose = ChooseLocalDirectory
	}
	return &Service{
		manager:     manager,
		defaultRoot: defaultRoot,
		choose:      choose,
	}
}

// PickDraft opens the native directory chooser starting at the configured default root
// without persisting or mutating any storage connection.
func (s *Service) PickDraft(ctx context.Context) (PickResponse, error) {
	selected, ok, err := s.choose(ctx, s.defaultRoot)
	if err != nil {
		return PickResponse{}, err
	}
	if ok {
		return PickResponse{RootPath: selected, Selected: true}, nil
	}
	return PickResponse{RootPath: s.defaultRoot, Selected: false}, nil
}

// PickConnection opens the native directory chooser for an existing local connection
// and updates its root_path if the user confirms a folder and the connection did not change.
func (s *Service) PickConnection(ctx context.Context, storageID string) (PickResponse, error) {
	if err := s.manager.EnsureMutable(storageID); err != nil {
		return PickResponse{}, err
	}
	before, err := s.manager.Record(storageID)
	if err != nil {
		return PickResponse{}, err
	}
	def, err := s.manager.ProviderDefinition(storageID)
	if err != nil {
		return PickResponse{}, err
	}
	if !def.Info.LocalPicker {
		return PickResponse{}, &fault.Error{
			Code:    fault.Validation,
			Message: "This storage does not support a local folder picker",
		}
	}

	root, _ := before.Config["root_path"].(string)
	selected, ok, err := s.choose(ctx, root)
	if err != nil {
		return PickResponse{}, err
	}

	if !ok {
		curRev, revErr := s.manager.Revision(storageID)
		if revErr != nil {
			if fe, ok := errors.AsType[*fault.Error](revErr); ok && fe.Code == fault.NotFound {
				return PickResponse{}, &fault.Error{
					Code:    fault.StorageChanged,
					Message: "Storage changed while choosing a directory",
				}
			}
			return PickResponse{}, revErr
		}
		if curRev != before.Revision {
			return PickResponse{}, &fault.Error{
				Code:    fault.StorageChanged,
				Message: "Storage changed while choosing a directory",
			}
		}
		return PickResponse{RootPath: root, Selected: false}, nil
	}

	expectedRev := before.Revision
	info, err := s.manager.Update(storageID, storage.UpdateRequest{
		Config:           map[string]any{"root_path": selected},
		ExpectedRevision: &expectedRev,
	})
	if err != nil {
		return PickResponse{}, err
	}
	if updatedRoot, hasRoot := info.Config["root_path"].(string); hasRoot {
		root = updatedRoot
	}
	return PickResponse{RootPath: root, Selected: true}, nil
}

func resolvePickedPath(raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs, nil
	}
	return resolved, nil
}
