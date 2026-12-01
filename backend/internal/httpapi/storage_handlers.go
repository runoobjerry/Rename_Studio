package httpapi

import (
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/jsonvalue"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func (s *Server) listStorages(*http.Request) (any, error) {
	return s.storages.ListConnections(), nil
}

func (s *Server) createStorage(r *http.Request) (any, error) {
	req, err := readCreateStorageRequest(r.Body)
	if err != nil {
		return nil, err
	}
	info, err := s.storages.Create(req)
	if err != nil {
		return nil, err
	}
	return response{status: http.StatusCreated, body: info}, nil
}

func (s *Server) getStorage(r *http.Request) (any, error) {
	return s.storages.Info(r.PathValue("storage_id"))
}

func (s *Server) updateStorage(r *http.Request) (any, error) {
	req, err := readUpdateStorageRequest(r.Body)
	if err != nil {
		return nil, err
	}
	return s.storages.Update(r.PathValue("storage_id"), req)
}

func (s *Server) deleteStorage(r *http.Request) (any, error) {
	if err := s.storages.Delete(r.PathValue("storage_id")); err != nil {
		return nil, err
	}
	return response{status: http.StatusNoContent}, nil
}

func (s *Server) getAppSettings(*http.Request) (any, error) {
	return s.storages.AppSettings(), nil
}

func (s *Server) patchAppSettings(r *http.Request) (any, error) {
	patch, err := readAppSettingsPatch(r.Body)
	if err != nil {
		return nil, err
	}
	return s.storages.UpdateAppSettings(patch)
}

func (s *Server) factoryReset(*http.Request) (any, error) {
	return s.storages.Reset()
}

func (s *Server) pickLocalFolderDraft(r *http.Request) (any, error) {
	return s.folderPicker.PickDraft(r.Context())
}

func (s *Server) pickStorageFolder(r *http.Request) (any, error) {
	return s.folderPicker.PickConnection(r.Context(), r.PathValue("storage_id"))
}

func readCreateStorageRequest(r io.Reader) (storage.CreateRequest, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return storage.CreateRequest{}, err
	}
	var out storage.CreateRequest
	out.ProviderType, _ = d.requiredString("provider_type", 0, 0)
	out.Name, _ = d.requiredString("name", 1, storage.MaxConnectionNameRunes)
	out.Config, _ = d.requiredMap("config")
	out.ClientSecret, _ = readOptionalNullableClientSecret(d, "client_secret")
	d.forbidExtra()
	if err := d.err(); err != nil {
		return storage.CreateRequest{}, err
	}
	return out, nil
}

func readUpdateStorageRequest(r io.Reader) (storage.UpdateRequest, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return storage.UpdateRequest{}, err
	}
	var out storage.UpdateRequest
	out.Name, _ = d.optionalNullableString("name", 1, storage.MaxConnectionNameRunes)
	out.Config, _ = d.optionalNullableMap("config")
	out.ClientSecret, _ = readOptionalNullableClientSecret(d, "client_secret")
	d.forbidExtra()
	if err := d.err(); err != nil {
		return storage.UpdateRequest{}, err
	}
	return out, nil
}

func readOptionalNullableClientSecret(d *objectDecoder, name string) (*string, bool) {
	raw, ok := d.lookup(name)
	if !ok || jsonvalue.IsNull(raw) {
		return nil, true
	}
	s, valid := d.parseBoundedString(raw, 1, storage.MaxClientSecretRunes, name)
	if !valid {
		return nil, false
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		d.addIssue("value_error", "OAuth client secret cannot be blank", name)
		return nil, false
	}
	return &trimmed, true
}

func readAppSettingsPatch(r io.Reader) (storage.AppSettingsPatch, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return storage.AppSettingsPatch{}, err
	}
	var patch storage.AppSettingsPatch

	if lang, ok := d.optionalString("language", storage.MinLanguageRunes, storage.MaxLanguageRunes); ok {
		if !storage.ValidLanguage(lang) {
			d.addIssue("string_pattern_mismatch", "String should match pattern", "language")
		} else {
			patch.LanguageSet = true
			patch.Language = lang
		}
	}

	if theme, ok := d.optionalEnum("theme", storage.ValidTheme, "Input should be 'light', 'dark' or 'system'"); ok {
		patch.ThemeSet = true
		patch.Theme = theme
	}

	if compact, ok := d.optionalBool("compact_rule_editor"); ok {
		patch.CompactRuleEditorSet = true
		patch.CompactRuleEditor = compact
	}

	if rawMap, ok := d.optionalRawMap("cloud_default_locations"); ok {
		patch.CloudDefaultLocsSet = true
		patch.CloudDefaultLocations = make(map[string]*storage.CloudDefaultLocation, len(rawMap))
		for _, key := range slices.Sorted(maps.Keys(rawMap)) {
			valRaw := rawMap[key]
			if jsonvalue.IsNull(valRaw) {
				patch.CloudDefaultLocations[key] = nil
				continue
			}
			sub, validObj := d.subObject(valRaw, "cloud_default_locations", key)
			if !validObj {
				continue
			}
			var entry storage.CloudDefaultLocation
			entry.AccountID, _ = sub.requiredString("account_id", 1, storage.MaxAccountIDRunes)
			loc, locOK, appErr := sub.requiredLocation("location")
			if appErr != nil {
				return storage.AppSettingsPatch{}, appErr
			}
			if locOK {
				if (loc.Kind == storage.LocationID || loc.Kind == storage.LocationPath) &&
					utf8.RuneCountInString(loc.Value) > storage.MaxCloudLocationRunes {
					sub.addIssue("value_error", "Invalid cloud location length", "location")
				} else {
					entry.Location = loc
				}
			}
			sub.forbidExtra()
			patch.CloudDefaultLocations[key] = &entry
		}
	}

	d.forbidExtra()
	if err := d.err(); err != nil {
		return storage.AppSettingsPatch{}, err
	}
	if err := storage.ValidatePreferencesPatchSize(patch); err != nil {
		return storage.AppSettingsPatch{}, invalidBody("value_error", err.Error())
	}
	return patch, nil
}
