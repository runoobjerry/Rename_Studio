package provider

import (
	_ "embed"
	"encoding/json"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

//go:embed builtin.json
var builtin []byte

func Registry() (*storage.Registry, error) {
	var definitions []storage.ProviderInfo
	if err := json.Unmarshal(builtin, &definitions); err != nil {
		return nil, err
	}
	return storage.NewRegistry(definitions)
}
