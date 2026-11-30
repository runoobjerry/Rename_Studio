package cloud

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// MaxClientIDRunes is the maximum rune length permitted for an OAuth client_id config field.
const MaxClientIDRunes = 200

// ValidateClientIDConfig validates and normalizes a cloud connection config containing only an optional client_id.
func ValidateClientIDConfig(config map[string]any, label string) (map[string]any, error) {
	for k := range config {
		if k != "client_id" {
			return nil, fmt.Errorf("unexpected config field %q", k)
		}
	}
	raw, exists := config["client_id"]
	if !exists || raw == nil {
		return map[string]any{"client_id": nil}, nil
	}
	clientID, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("%s must be a string", label)
	}
	if utf8.RuneCountInString(clientID) > MaxClientIDRunes {
		return nil, fmt.Errorf("%s exceeds maximum length", label)
	}
	trimmed := strings.TrimSpace(clientID)
	if trimmed == "" {
		return nil, fmt.Errorf("%s cannot be blank", label)
	}
	return map[string]any{"client_id": trimmed}, nil
}

// DecodeJSONObject strictly decodes a single JSON object into out, rejecting non-objects and trailing tokens.
func DecodeJSONObject(raw []byte, out any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return io.ErrUnexpectedEOF
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(out); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// HasUnknownOutcome reports whether any batch rename outcome failed with fault.RenameOutcomeUnknown.
func HasUnknownOutcome(outcomes map[string]storage.RenameOutcome) bool {
	for _, out := range outcomes {
		var fe *fault.Error
		if out.Err != nil && errors.As(out.Err, &fe) && fe.Code == fault.RenameOutcomeUnknown {
			return true
		}
	}
	return false
}

// AncestrySummary holds derived locations, display paths, and ancestor IDs
// computed from a root-to-directory ancestry chain.
type AncestrySummary struct {
	RootID         string
	DirID          string
	DisplayPath    string
	ParentPath     *string
	Canonical      storage.Location
	ParentLocation *storage.Location
	AncestorIDs    map[string]struct{}
}

// SummarizeAncestry derives locations, display paths, and ancestor IDs from a root-to-directory chain.
// If encode is non-nil, each non-root path segment is transformed with encode before joining.
func SummarizeAncestry(chain []storage.DirectoryAncestryNode, encode func(string) string) AncestrySummary {
	if len(chain) == 0 {
		return AncestrySummary{
			Canonical:   storage.RootLocation(),
			AncestorIDs: map[string]struct{}{},
		}
	}
	dirID := chain[len(chain)-1].ID
	names := make([]string, 0, len(chain)-1)
	ancestors := make(map[string]struct{}, len(chain))
	for i, node := range chain {
		ancestors[node.ID] = struct{}{}
		if i > 0 {
			seg := node.Name
			if encode != nil {
				seg = encode(seg)
			}
			names = append(names, seg)
		}
	}
	summary := AncestrySummary{
		RootID:      chain[0].ID,
		DirID:       dirID,
		DisplayPath: strings.Join(names, "/"),
		Canonical:   storage.RootLocation(),
		AncestorIDs: ancestors,
	}
	if len(chain) > 1 {
		summary.Canonical = storage.IDLocation(dirID)
		pPath := strings.Join(names[:len(names)-1], "/")
		summary.ParentPath = &pPath
		pLoc := storage.RootLocation()
		if len(chain) > 2 {
			pLoc = storage.IDLocation(chain[len(chain)-2].ID)
		}
		summary.ParentLocation = &pLoc
	}
	return summary
}
