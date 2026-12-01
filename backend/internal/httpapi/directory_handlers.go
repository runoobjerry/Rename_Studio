package httpapi

import (
	"io"
	"net/http"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type listFilesRequest struct {
	Location       storage.Location
	Refresh        bool
	ReuseAncestors bool
	ParentLocation *storage.Location
}

func (s *Server) listFiles(r *http.Request) (any, error) {
	req, err := readListFilesRequest(r.Body)
	if err != nil {
		return nil, err
	}
	mode := directory.ModeCached
	if req.Refresh {
		if req.ReuseAncestors {
			mode = directory.ModeNavigate
		} else {
			mode = directory.ModeRefresh
		}
	}
	return s.directories.ListDirectory(r.Context(), r.PathValue("storage_id"), req.Location, directory.ListOptions{
		Mode:           mode,
		ParentLocation: req.ParentLocation,
	})
}

func readListFilesRequest(r io.Reader) (listFilesRequest, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return listFilesRequest{}, err
	}
	var out listFilesRequest
	out.Location, err = d.optionalLocation("location", storage.RootLocation())
	if err != nil {
		return listFilesRequest{}, err
	}
	out.Refresh, _ = d.optionalBool("refresh")
	out.ReuseAncestors, _ = d.optionalBool("reuse_ancestors")
	out.ParentLocation, err = d.optionalNullableLocation("parent_location")
	if err != nil {
		return listFilesRequest{}, err
	}
	if err := d.err(); err != nil {
		return listFilesRequest{}, err
	}
	return out, nil
}
