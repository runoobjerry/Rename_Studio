package storage

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

const (
	LocationRoot = "root"
	LocationID   = "id"
	LocationPath = "path"
)

// Location identifies a storage root, opaque provider ID, or root-relative path.
type Location struct {
	Kind  string
	Value string
}

func RootLocation() Location {
	return Location{Kind: LocationRoot}
}

func IDLocation(id string) Location {
	return Location{Kind: LocationID, Value: id}
}

func PathLocation(path string) Location {
	return Location{Kind: LocationPath, Value: path}
}

func (l Location) MarshalJSON() ([]byte, error) {
	if l.Kind == LocationRoot {
		return []byte(`{"kind":"root"}`), nil
	}
	return json.Marshal(struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}{
		Kind:  l.Kind,
		Value: l.Value,
	})
}

// NormalizeStoragePath normalizes separators to "/" and rejects "." or ".." segments.
func NormalizeStoragePath(raw string) (string, error) {
	replaced := strings.ReplaceAll(raw, "\\", "/")
	segments := strings.Split(replaced, "/")
	parts := make([]string, 0, len(segments))
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", &fault.Error{
				Code:    fault.Validation,
				Message: "Directory path cannot contain '.' or '..'",
			}
		}
		parts = append(parts, seg)
	}
	return strings.Join(parts, "/"), nil
}

// ValidateLocation validates and normalizes a StorageLocation.
func ValidateLocation(loc Location) (Location, error) {
	switch loc.Kind {
	case LocationRoot:
		if loc.Value != "" {
			return Location{}, &fault.Error{
				Code:    fault.Validation,
				Message: "Root location must not include a value",
			}
		}
		return RootLocation(), nil
	case LocationID:
		if utf8.RuneCountInString(loc.Value) < 1 {
			return Location{}, &fault.Error{
				Code:    fault.Validation,
				Message: "Location ID must not be empty",
			}
		}
		return loc, nil
	case LocationPath:
		normalized, err := NormalizeStoragePath(loc.Value)
		if err != nil {
			return Location{}, err
		}
		return PathLocation(normalized), nil
	default:
		return Location{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Unsupported storage location kind",
		}
	}
}
