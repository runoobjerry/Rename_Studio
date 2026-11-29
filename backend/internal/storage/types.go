package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"unicode/utf8"
)

const (
	DefaultConnectionID      = "default-local"
	DefaultConnectionName    = "Local Files"
	StateSchemaVersion       = 3
	MaxCloudDefaultLocations = 100
	MaxPreferencesBytes      = 131072
	MaxConnectionNameRunes   = 20
	MaxClientSecretRunes     = 4096
	MaxAccountIDRunes        = 200
	MaxStorageKeyRunes       = 200
	MaxCloudLocationRunes    = 4096
	MaxLanguageRunes         = 63
	MinLanguageRunes         = 2
)

var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$`)

func ValidLanguage(value string) bool {
	n := utf8.RuneCountInString(value)
	return n >= MinLanguageRunes && n <= MaxLanguageRunes && languagePattern.MatchString(value)
}

func ValidTheme(value string) bool {
	return value == "light" || value == "dark" || value == "system"
}

// CloudDefaultLocation stores a per-connection default directory bound to a specific account.
type CloudDefaultLocation struct {
	AccountID string   `json:"account_id"`
	Location  Location `json:"location"`
}

// AppPreferences holds user-facing application preferences persisted in settings.json.
type AppPreferences struct {
	Language              string                          `json:"language"`
	Theme                 string                          `json:"theme"`
	CompactRuleEditor     bool                            `json:"compact_rule_editor"`
	CloudDefaultLocations map[string]CloudDefaultLocation `json:"cloud_default_locations"`
}

func DefaultPreferences() AppPreferences {
	return AppPreferences{
		Language:              "auto",
		Theme:                 "system",
		CompactRuleEditor:     false,
		CloudDefaultLocations: map[string]CloudDefaultLocation{},
	}
}

// AppSettings is the public response shape for GET/PATCH /app-settings and factory-reset.
type AppSettings struct {
	Preferences AppPreferences `json:"preferences"`
}

// AppSettingsPatch carries partial preference updates.
// In CloudDefaultLocations, a nil entry deletes that storage_id's saved default.
type AppSettingsPatch struct {
	LanguageSet           bool
	Language              string
	ThemeSet              bool
	Theme                 string
	CompactRuleEditorSet  bool
	CompactRuleEditor     bool
	CloudDefaultLocsSet   bool
	CloudDefaultLocations map[string]*CloudDefaultLocation
}

// Record represents a persisted storage connection, including private credentials.
type Record struct {
	StorageID    string
	ProviderType string
	Name         string
	Config       map[string]any
	Revision     int
	Credentials  map[string]string
}

// State is the in-memory representation of settings.json (schema_version 3).
type State struct {
	SchemaVersion   int
	Preferences     AppPreferences
	Connections     map[string]Record
	ConnectionOrder []string
}

// StorageInfo is the sanitized public view of a storage connection.
// Credentials are never exposed.
type StorageInfo struct {
	StorageID          string         `json:"storage_id"`
	ProviderType       string         `json:"provider_type"`
	Name               string         `json:"name"`
	Config             map[string]any `json:"config"`
	Revision           int            `json:"revision"`
	Busy               bool           `json:"busy"`
	HasClientSecret    bool           `json:"has_client_secret"`
	AccountID          *string        `json:"account_id"`
	AccountDisplayName *string        `json:"account_display_name"`
	AccountEmail       *string        `json:"account_email"`
}

// CreateRequest is the validated input for creating a new storage connection.
type CreateRequest struct {
	ProviderType string
	Name         string
	Config       map[string]any
	ClientSecret *string
}

// UpdateRequest is the validated input for updating an existing storage connection.
// Nil fields preserve their previous values.
// ExpectedRevision, when non-nil, requires the connection's current revision to match
// atomically under commit serialization (used by interactive folder picker updates).
type UpdateRequest struct {
	Name             *string
	Config           map[string]any
	ClientSecret     *string
	ExpectedRevision *int
}

type AuthorizationStatus struct {
	Configured         bool    `json:"configured"`
	Connected          bool    `json:"connected"`
	AccountID          *string `json:"account_id"`
	AccountDisplayName *string `json:"account_display_name"`
	AccountEmail       *string `json:"account_email"`
}

type AuthorizationStart struct {
	AuthorizationURL string `json:"authorization_url"`
	State            string `json:"state"`
}

// Info builds a sanitized public StorageInfo copy from a Record.
func (r Record) Info(busy bool) StorageInfo {
	return StorageInfo{
		StorageID:          r.StorageID,
		ProviderType:       r.ProviderType,
		Name:               r.Name,
		Config:             CloneConfig(r.Config),
		Revision:           r.Revision,
		Busy:               busy,
		HasClientSecret:    r.Credentials["client_secret"] != "",
		AccountID:          credPtr(r.Credentials, "account_id"),
		AccountDisplayName: credPtr(r.Credentials, "account_display_name"),
		AccountEmail:       credPtr(r.Credentials, "account_email"),
	}
}

func credPtr(creds map[string]string, key string) *string {
	v, ok := creds[key]
	if !ok {
		return nil
	}
	copyVal := v
	return &copyVal
}

// ValidatePreferencesSize checks connection count, key lengths, and serialized UTF-8 byte size.
func ValidatePreferencesSize(prefs AppPreferences) error {
	if len(prefs.CloudDefaultLocations) > MaxCloudDefaultLocations {
		return errors.New("too many cloud connections")
	}
	for storageID := range prefs.CloudDefaultLocations {
		n := utf8.RuneCountInString(storageID)
		if n < 1 || n > MaxStorageKeyRunes {
			return errors.New("invalid cloud connection key")
		}
	}
	if prefs.CloudDefaultLocations == nil {
		prefs.CloudDefaultLocations = map[string]CloudDefaultLocation{}
	}
	encoded, err := EncodeUnescapedJSON(prefs)
	if err != nil {
		return err
	}
	if len(encoded) > MaxPreferencesBytes {
		return errors.New("preferences exceed the size limit")
	}
	return nil
}

// EncodeUnescapedJSON encodes v as compact UTF-8 JSON without HTML escaping.
func EncodeUnescapedJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func EqualPreferences(a, b AppPreferences) bool {
	return a.Language == b.Language &&
		a.Theme == b.Theme &&
		a.CompactRuleEditor == b.CompactRuleEditor &&
		maps.Equal(a.CloudDefaultLocations, b.CloudDefaultLocations)
}

func ClonePreferences(src AppPreferences) AppPreferences {
	dst := AppPreferences{
		Language:              src.Language,
		Theme:                 src.Theme,
		CompactRuleEditor:     src.CompactRuleEditor,
		CloudDefaultLocations: make(map[string]CloudDefaultLocation, len(src.CloudDefaultLocations)),
	}
	maps.Copy(dst.CloudDefaultLocations, src.CloudDefaultLocations)
	return dst
}

func CloneConfig(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneValue(v)
	}
	return dst
}

func cloneValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return CloneConfig(val)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = cloneValue(elem)
		}
		return out
	default:
		return val
	}
}

func CloneCredentials(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	maps.Copy(dst, src)
	return dst
}

func CloneRecord(src Record) Record {
	return Record{
		StorageID:    src.StorageID,
		ProviderType: src.ProviderType,
		Name:         src.Name,
		Config:       CloneConfig(src.Config),
		Revision:     src.Revision,
		Credentials:  CloneCredentials(src.Credentials),
	}
}

func CloneState(src State) State {
	conns := make(map[string]Record, len(src.Connections))
	for id, rec := range src.Connections {
		conns[id] = CloneRecord(rec)
	}
	return State{
		SchemaVersion:   src.SchemaVersion,
		Preferences:     ClonePreferences(src.Preferences),
		Connections:     conns,
		ConnectionOrder: slices.Clone(src.ConnectionOrder),
	}
}
