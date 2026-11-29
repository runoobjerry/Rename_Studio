package httpapi

import (
	"io"
	"net/http"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/jsonvalue"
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
	out := listFilesRequest{
		Location: storage.RootLocation(),
	}

	if rawLoc, ok := d.lookup("location"); ok {
		loc, valid, appErr := d.decodeLocation(rawLoc, "location")
		if appErr != nil {
			return listFilesRequest{}, appErr
		}
		if valid {
			out.Location = loc
		}
	}
	if refresh, ok := d.optionalBool("refresh"); ok {
		out.Refresh = refresh
	}
	if reuse, ok := d.optionalBool("reuse_ancestors"); ok {
		out.ReuseAncestors = reuse
	}
	if rawParent, ok := d.lookup("parent_location"); ok && !jsonvalue.IsNull(rawParent) {
		loc, valid, appErr := d.decodeLocation(rawParent, "parent_location")
		if appErr != nil {
			return listFilesRequest{}, appErr
		}
		if valid {
			out.ParentLocation = &loc
		}
	}

	if err := d.err(); err != nil {
		return listFilesRequest{}, err
	}
	return out, nil
}
