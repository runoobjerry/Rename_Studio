package httpapi

import (
	"io"
	"net/http"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func (s *Server) createPreview(r *http.Request) (any, error) {
	req, err := readPreviewRequest(r.Body, r.PathValue("storage_id"))
	if err != nil {
		return nil, err
	}
	return s.rename.Preview.Preview(r.Context(), req)
}

func (s *Server) releasePreview(r *http.Request) (any, error) {
	// Releasing a stale preview works even after its connection is deleted,
	// without touching providers or cancelling an in-flight execution.
	s.rename.Store.Release(r.PathValue("preview_id"), r.PathValue("storage_id"))
	return response{status: http.StatusNoContent}, nil
}

func (s *Server) executeRename(r *http.Request) (any, error) {
	previewID, err := readExecuteRequest(r.Body)
	if err != nil {
		return nil, err
	}
	return s.rename.Execute.Execute(r.Context(), previewID)
}

func (s *Server) getRenameProgress(r *http.Request) (any, error) {
	return s.rename.Execute.Progress(r.PathValue("preview_id"))
}

func (s *Server) executeSingleRename(r *http.Request) (any, error) {
	req, err := readSingleExecuteRequest(r.Body)
	if err != nil {
		return nil, err
	}
	return s.rename.Single.Execute(r.Context(), r.PathValue("storage_id"), req)
}

func readPreviewRequest(r io.Reader, storageID string) (rename.PreviewRequest, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return rename.PreviewRequest{}, err
	}
	loc, err := d.optionalLocation("location", storage.RootLocation())
	if err != nil {
		return rename.PreviewRequest{}, err
	}
	out := rename.PreviewRequest{
		StorageID: storageID,
		Location:  &loc,
	}

	out.FileIDs, _ = d.requiredStringSlice("file_ids", 1)

	var rulesErr error
	if rawRules, ok := d.lookup("rules"); ok {
		var specs []rules.Spec
		specs, rulesErr = rules.DecodeSpecs(rawRules)
		if rulesErr == nil {
			out.Rules = specs
		}
	}

	out.TargetName, _ = d.optionalNullableString("target_name", 0, 0)
	out.PreviousPreviewID, _ = d.optionalNullableString("previous_preview_id", 1, 0)

	if err := d.err(); err != nil {
		return rename.PreviewRequest{}, err
	}
	if rulesErr != nil {
		return rename.PreviewRequest{}, rulesErr
	}

	if out.TargetName != nil {
		if len(out.FileIDs) != 1 {
			return rename.PreviewRequest{}, invalidBody("value_error", "A target name requires exactly one selected item")
		}
		if len(out.Rules) > 0 {
			return rename.PreviewRequest{}, invalidBody("value_error", "A target name cannot be combined with rename rules")
		}
	}
	return out, nil
}

func readSingleExecuteRequest(r io.Reader) (rename.SingleExecuteRequest, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return rename.SingleExecuteRequest{}, err
	}
	var out rename.SingleExecuteRequest

	out.OperationID, _ = d.requiredUUID("operation_id")
	out.FileID, _ = d.requiredString("file_id", 1, 0)
	out.OriginalName, _ = d.requiredString("original_name", 0, 0)
	out.TargetName, _ = d.requiredString("target_name", 0, 0)
	out.Revision, _ = d.requiredInt("revision", 1)

	out.Location, err = d.optionalLocation("location", storage.RootLocation())
	if err != nil {
		return rename.SingleExecuteRequest{}, err
	}

	d.forbidExtra()
	if err := d.err(); err != nil {
		return rename.SingleExecuteRequest{}, err
	}
	return out, nil
}

// The execution contract ignores extra properties and requires a nonempty string.
func readExecuteRequest(r io.Reader) (string, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return "", err
	}
	id, _ := d.requiredString("preview_id", 1, 0)
	if err := d.err(); err != nil {
		return "", err
	}
	return id, nil
}
