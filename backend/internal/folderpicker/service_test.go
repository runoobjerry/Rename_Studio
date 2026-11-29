package folderpicker_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func setupManager(t *testing.T) (*storage.Manager, string, string) {
	t.Helper()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "files")
	stateFile := filepath.Join(tmp, "settings.json")
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := storage.Bootstrap(reg, statefile.New(stateFile, nil), root, storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return mgr, root, stateFile
}

func TestPickDraftSelectedAndCanceledWithoutMutatingState(t *testing.T) {
	mgr, defaultRoot, stateFile := setupManager(t)
	beforeBytes, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	chosen := filepath.Join(t.TempDir(), "not-created-yet")

	for _, selected := range []bool{true, false} {
		svc := folderpicker.NewService(mgr, defaultRoot, func(_ context.Context, initial string) (string, bool, error) {
			if initial != defaultRoot {
				t.Fatalf("expected initial dir %q, got %q", defaultRoot, initial)
			}
			if selected {
				return chosen, true, nil
			}
			return "", false, nil
		})
		res, err := svc.PickDraft(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		wantPath := defaultRoot
		if selected {
			wantPath = chosen
		}
		if res.Selected != selected || res.RootPath != wantPath {
			t.Fatalf("selected=%v: got %+v, want path=%q", selected, res, wantPath)
		}
		afterBytes, err := os.ReadFile(stateFile)
		if err != nil || string(afterBytes) != string(beforeBytes) {
			t.Fatal("PickDraft modified settings.json")
		}
		if _, err := os.Stat(chosen); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("PickDraft should not create the chosen directory")
		}
	}
}

func TestPickConnectionUpdatesRootAndChecksRevisionAndBusy(t *testing.T) {
	mgr, defaultRoot, _ := setupManager(t)
	newDir := t.TempDir()
	resolvedNewDir, err := filepath.EvalSymlinks(newDir)
	if err != nil {
		t.Fatal(err)
	}
	resolvedDefaultRoot, err := filepath.EvalSymlinks(defaultRoot)
	if err != nil {
		t.Fatal(err)
	}

	// Cancel preserves existing root and revision.
	cancelSvc := folderpicker.NewService(mgr, defaultRoot, func(_ context.Context, initial string) (string, bool, error) {
		if initial != resolvedDefaultRoot {
			t.Fatalf("expected initial %q, got %q", resolvedDefaultRoot, initial)
		}
		return "", false, nil
	})
	cancelRes, err := cancelSvc.PickConnection(context.Background(), storage.DefaultConnectionID)
	if err != nil || cancelRes.Selected || cancelRes.RootPath != resolvedDefaultRoot {
		t.Fatalf("cancel pick: %+v %v", cancelRes, err)
	}
	if rev, _ := mgr.Revision(storage.DefaultConnectionID); rev != 1 {
		t.Fatalf("cancel pick changed revision to %d", rev)
	}

	// Selection updates root_path and bumps revision.
	selectSvc := folderpicker.NewService(mgr, defaultRoot, func(context.Context, string) (string, bool, error) {
		return newDir, true, nil
	})
	selRes, err := selectSvc.PickConnection(context.Background(), storage.DefaultConnectionID)
	if err != nil || !selRes.Selected || selRes.RootPath != resolvedNewDir {
		t.Fatalf("select pick: %+v %v", selRes, err)
	}
	if rev, _ := mgr.Revision(storage.DefaultConnectionID); rev != 2 {
		t.Fatalf("expected revision 2, got %d", rev)
	}

	// Busy connection rejects before invoking chooser.
	called := false
	busySvc := folderpicker.NewService(mgr, defaultRoot, func(context.Context, string) (string, bool, error) {
		called = true
		return "", false, nil
	})
	guard, err := mgr.AcquireExecution(storage.DefaultConnectionID, 2)
	if err != nil {
		t.Fatal(err)
	}
	_, err = busySvc.PickConnection(context.Background(), storage.DefaultConnectionID)
	guard.Release()
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageBusy || called {
		t.Fatalf("expected STORAGE_BUSY without calling chooser: err=%v called=%v", err, called)
	}

	// Cloud provider without local_picker rejects with VALIDATION_ERROR.
	cloud, err := mgr.Create(storage.CreateRequest{ProviderType: "onedrive", Name: "Cloud", Config: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = busySvc.PickConnection(context.Background(), cloud.StorageID)
	if !errors.As(err, &fe) || fe.Code != fault.Validation || called {
		t.Fatalf("expected VALIDATION_ERROR for onedrive picker: err=%v called=%v", err, called)
	}

	// Connection changed while picker is open returns STORAGE_CONNECTION_CHANGED.
	thirdDir := t.TempDir()
	racedSvc := folderpicker.NewService(mgr, defaultRoot, func(context.Context, string) (string, bool, error) {
		if _, err := mgr.Update(storage.DefaultConnectionID, storage.UpdateRequest{
			Config: map[string]any{"root_path": defaultRoot},
		}); err != nil {
			t.Fatalf("concurrent update failed: %v", err)
		}
		return thirdDir, true, nil
	})
	_, err = racedSvc.PickConnection(context.Background(), storage.DefaultConnectionID)
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
	}
	rec, _ := mgr.Record(storage.DefaultConnectionID)
	if rec.Config["root_path"] != resolvedDefaultRoot {
		t.Fatalf("stale picker overwrote concurrent root update: %#v", rec.Config)
	}

	// Non-default local connection deleted while picker is open returns STORAGE_CONNECTION_CHANGED.
	extra, err := mgr.Create(storage.CreateRequest{
		ProviderType: "local", Name: "Extra", Config: map[string]any{"root_path": newDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	deletedSvc := folderpicker.NewService(mgr, defaultRoot, func(context.Context, string) (string, bool, error) {
		if err := mgr.Delete(extra.StorageID); err != nil {
			t.Fatalf("concurrent delete failed: %v", err)
		}
		return thirdDir, true, nil
	})
	_, err = deletedSvc.PickConnection(context.Background(), extra.StorageID)
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED after delete, got %v", err)
	}
}
