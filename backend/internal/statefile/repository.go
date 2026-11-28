package statefile

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// Repository persists the v3 storage state JSON document atomically.
type Repository struct {
	path   string
	logger *logging.Logger
}

func New(path string, logger *logging.Logger) *Repository {
	return &Repository{path: path, logger: logger}
}

func (r *Repository) Path() string {
	return r.path
}

// Load reads and strictly validates settings.json.
// Returns (nil, nil) if the file does not exist; corrupt or unreadable files
// return PROVIDER_ERROR without modifying the file on disk.
func (r *Repository) Load() (*storage.State, error) {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, invalidStateError(err)
	}
	state, err := DecodeState(data)
	if err != nil {
		return nil, invalidStateError(err)
	}
	return &state, nil
}

// Save writes the full state document to a same-directory temp file, flushes it,
// sets owner-only permissions on Unix, and atomically replaces the target file.
func (r *Repository) Save(state storage.State) error {
	payload, err := EncodeState(state)
	if err != nil {
		return saveStateError(err)
	}
	dir := filepath.Dir(r.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return saveStateError(err)
	}
	suffix, err := randomHex(16)
	if err != nil {
		return saveStateError(err)
	}
	tmpPath := fmt.Sprintf("%s.%s.tmp", r.path, suffix)

	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return saveStateError(err)
	}

	cleanup := true
	defer func() {
		if !cleanup {
			return
		}
		if removeErr := os.Remove(tmpPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			if r.logger != nil {
				r.logger.Printf(slog.LevelWarn, "Storage", "Could not remove temporary storage state file")
			}
		}
	}()

	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		return saveStateError(err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return saveStateError(err)
	}
	if err := f.Close(); err != nil {
		return saveStateError(err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return saveStateError(err)
	}
	if err := replaceFile(tmpPath, r.path); err != nil {
		return saveStateError(err)
	}
	cleanup = false
	return nil
}

func invalidStateError(cause error) error {
	return &fault.Error{
		Code:    fault.Provider,
		Message: "Storage state is invalid; restore its backup before starting",
		Cause:   cause,
	}
}

func saveStateError(cause error) error {
	return &fault.Error{
		Code:    fault.Provider,
		Message: "Could not save storage state",
		Cause:   cause,
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// EncodeState formats a v3 state document matching Python's 2-space indented JSON
// while preserving connection insertion order and omitting HTML escaping.
func EncodeState(state storage.State) ([]byte, error) {
	version := state.SchemaVersion
	if version == 0 {
		version = storage.StateSchemaVersion
	}
	prefs := storage.ClonePreferences(state.Preferences)

	doc := stateJSON{
		SchemaVersion: version,
		Preferences:   prefs,
		Connections:   orderedConnections{order: state.ConnectionOrder, records: state.Connections},
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

type stateJSON struct {
	SchemaVersion int                    `json:"schema_version"`
	Preferences   storage.AppPreferences `json:"preferences"`
	Connections   orderedConnections     `json:"connections"`
}

type recordJSON struct {
	StorageID    string            `json:"storage_id"`
	ProviderType string            `json:"provider_type"`
	Name         string            `json:"name"`
	Config       map[string]any    `json:"config"`
	Revision     int               `json:"revision"`
	Credentials  map[string]string `json:"credentials"`
}

type orderedConnections struct {
	order   []string
	records map[string]storage.Record
}

func (o orderedConnections) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	written := 0
	seen := make(map[string]bool, len(o.records))
	writeEntry := func(id string, rec storage.Record) error {
		if written > 0 {
			buf.WriteByte(',')
		}
		keyBytes, err := storage.EncodeUnescapedJSON(id)
		if err != nil {
			return err
		}
		cfg := rec.Config
		if cfg == nil {
			cfg = map[string]any{}
		}
		creds := rec.Credentials
		if creds == nil {
			creds = map[string]string{}
		}
		if rec.Revision < 1 {
			return fmt.Errorf("invalid revision %d for connection %q", rec.Revision, rec.StorageID)
		}
		valBytes, err := storage.EncodeUnescapedJSON(recordJSON{
			StorageID:    rec.StorageID,
			ProviderType: rec.ProviderType,
			Name:         rec.Name,
			Config:       cfg,
			Revision:     rec.Revision,
			Credentials:  creds,
		})
		if err != nil {
			return err
		}
		buf.Write(keyBytes)
		buf.WriteByte(':')
		buf.Write(valBytes)
		written++
		return nil
	}

	for _, id := range o.order {
		rec, ok := o.records[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		if err := writeEntry(id, rec); err != nil {
			return nil, err
		}
	}
	for id, rec := range o.records {
		if seen[id] {
			continue
		}
		if err := writeEntry(id, rec); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// DecodeState strictly parses a v3 JSON state document.
func DecodeState(data []byte) (storage.State, error) {
	fields, _, err := parseJSONObject(data)
	if err != nil {
		return storage.State{}, err
	}
	for k := range fields {
		switch k {
		case "schema_version", "preferences", "connections":
		default:
			return storage.State{}, fmt.Errorf("unexpected top-level field %q", k)
		}
	}

	schemaVersion := storage.StateSchemaVersion
	if raw, ok := fields["schema_version"]; ok {
		v, err := parseStrictInt(raw)
		if err != nil || v != storage.StateSchemaVersion {
			return storage.State{}, errors.New("unsupported schema_version")
		}
		schemaVersion = v
	}

	prefs := storage.DefaultPreferences()
	if raw, ok := fields["preferences"]; ok {
		parsed, err := decodePreferences(raw)
		if err != nil {
			return storage.State{}, err
		}
		prefs = parsed
	}

	rawConns, ok := fields["connections"]
	if !ok {
		return storage.State{}, errors.New("missing connections")
	}
	connFields, order, err := parseJSONObject(rawConns)
	if err != nil {
		return storage.State{}, fmt.Errorf("invalid connections: %w", err)
	}
	conns := make(map[string]storage.Record, len(connFields))
	for _, key := range order {
		rec, err := decodeRecord(connFields[key])
		if err != nil {
			return storage.State{}, fmt.Errorf("invalid connection %q: %w", key, err)
		}
		if key != rec.StorageID {
			return storage.State{}, errors.New("connection key mismatch")
		}
		conns[key] = rec
	}

	return storage.State{
		SchemaVersion:   schemaVersion,
		Preferences:     prefs,
		Connections:     conns,
		ConnectionOrder: order,
	}, nil
}

func decodePreferences(raw json.RawMessage) (storage.AppPreferences, error) {
	fields, _, err := parseJSONObject(raw)
	if err != nil {
		return storage.AppPreferences{}, fmt.Errorf("invalid preferences: %w", err)
	}
	for k := range fields {
		switch k {
		case "language", "theme", "compact_rule_editor", "cloud_default_locations":
		default:
			return storage.AppPreferences{}, fmt.Errorf("unexpected preferences field %q", k)
		}
	}

	prefs := storage.DefaultPreferences()
	if rawLang, ok := fields["language"]; ok {
		lang, ok := parseJSONString(rawLang)
		if !ok || !storage.ValidLanguage(lang) {
			return storage.AppPreferences{}, errors.New("invalid language preference")
		}
		prefs.Language = lang
	}
	if rawTheme, ok := fields["theme"]; ok {
		theme, ok := parseJSONString(rawTheme)
		if !ok || !storage.ValidTheme(theme) {
			return storage.AppPreferences{}, errors.New("invalid theme preference")
		}
		prefs.Theme = theme
	}
	if rawCompact, ok := fields["compact_rule_editor"]; ok {
		compact, ok := parseStrictBool(rawCompact)
		if !ok {
			return storage.AppPreferences{}, errors.New("invalid compact_rule_editor preference")
		}
		prefs.CompactRuleEditor = compact
	}
	if rawLocs, ok := fields["cloud_default_locations"]; ok {
		locFields, _, err := parseJSONObject(rawLocs)
		if err != nil {
			return storage.AppPreferences{}, fmt.Errorf("invalid cloud_default_locations: %w", err)
		}
		locs := make(map[string]storage.CloudDefaultLocation, len(locFields))
		for storageID, rawItem := range locFields {
			item, err := decodeCloudDefaultLocation(rawItem)
			if err != nil {
				return storage.AppPreferences{}, err
			}
			locs[storageID] = item
		}
		prefs.CloudDefaultLocations = locs
	}

	if err := storage.ValidatePreferencesSize(prefs); err != nil {
		return storage.AppPreferences{}, err
	}
	return prefs, nil
}

func decodeCloudDefaultLocation(raw json.RawMessage) (storage.CloudDefaultLocation, error) {
	fields, _, err := parseJSONObject(raw)
	if err != nil {
		return storage.CloudDefaultLocation{}, errors.New("invalid cloud default location")
	}
	for k := range fields {
		switch k {
		case "account_id", "location":
		default:
			return storage.CloudDefaultLocation{}, fmt.Errorf("unexpected cloud default location field %q", k)
		}
	}
	rawAcc, ok := fields["account_id"]
	if !ok {
		return storage.CloudDefaultLocation{}, errors.New("missing account_id")
	}
	accID, ok := parseJSONString(rawAcc)
	if !ok {
		return storage.CloudDefaultLocation{}, errors.New("invalid account_id")
	}
	if n := utf8.RuneCountInString(accID); n < 1 || n > storage.MaxAccountIDRunes {
		return storage.CloudDefaultLocation{}, errors.New("invalid account_id length")
	}

	rawLoc, ok := fields["location"]
	if !ok {
		return storage.CloudDefaultLocation{}, errors.New("missing location")
	}
	loc, err := decodeLocation(rawLoc)
	if err != nil {
		return storage.CloudDefaultLocation{}, err
	}
	if (loc.Kind == storage.LocationID || loc.Kind == storage.LocationPath) &&
		utf8.RuneCountInString(loc.Value) > storage.MaxCloudLocationRunes {
		return storage.CloudDefaultLocation{}, errors.New("invalid cloud location length")
	}
	return storage.CloudDefaultLocation{
		AccountID: accID,
		Location:  loc,
	}, nil
}

func decodeLocation(raw json.RawMessage) (storage.Location, error) {
	fields, _, err := parseJSONObject(raw)
	if err != nil {
		return storage.Location{}, errors.New("invalid location")
	}
	rawKind, ok := fields["kind"]
	if !ok {
		return storage.Location{}, errors.New("missing location kind")
	}
	kind, ok := parseJSONString(rawKind)
	if !ok {
		return storage.Location{}, errors.New("invalid location kind")
	}
	switch kind {
	case storage.LocationRoot:
		if len(fields) != 1 {
			return storage.Location{}, errors.New("unexpected field in root location")
		}
		return storage.RootLocation(), nil
	case storage.LocationID:
		for k := range fields {
			if k != "kind" && k != "value" {
				return storage.Location{}, errors.New("unexpected field in id location")
			}
		}
		rawVal, ok := fields["value"]
		if !ok {
			return storage.Location{}, errors.New("missing id location value")
		}
		val, ok := parseJSONString(rawVal)
		if !ok || utf8.RuneCountInString(val) < 1 {
			return storage.Location{}, errors.New("invalid id location value")
		}
		return storage.IDLocation(val), nil
	case storage.LocationPath:
		for k := range fields {
			if k != "kind" && k != "value" {
				return storage.Location{}, errors.New("unexpected field in path location")
			}
		}
		rawVal, ok := fields["value"]
		if !ok {
			return storage.Location{}, errors.New("missing path location value")
		}
		val, ok := parseJSONString(rawVal)
		if !ok {
			return storage.Location{}, errors.New("invalid path location value")
		}
		normalized, err := storage.NormalizeStoragePath(val)
		if err != nil {
			return storage.Location{}, err
		}
		return storage.PathLocation(normalized), nil
	default:
		return storage.Location{}, errors.New("unsupported location kind")
	}
}

func decodeRecord(raw json.RawMessage) (storage.Record, error) {
	fields, _, err := parseJSONObject(raw)
	if err != nil {
		return storage.Record{}, err
	}
	for k := range fields {
		switch k {
		case "storage_id", "provider_type", "name", "config", "revision", "credentials":
		default:
			return storage.Record{}, fmt.Errorf("unexpected connection field %q", k)
		}
	}

	storageID, ok := requireString(fields, "storage_id")
	if !ok {
		return storage.Record{}, errors.New("invalid storage_id")
	}
	providerType, ok := requireString(fields, "provider_type")
	if !ok {
		return storage.Record{}, errors.New("invalid provider_type")
	}
	name, ok := requireString(fields, "name")
	if !ok {
		return storage.Record{}, errors.New("invalid name")
	}

	rawConfig, ok := fields["config"]
	if !ok {
		return storage.Record{}, errors.New("missing config")
	}
	if !isJSONObjectBytes(rawConfig) {
		return storage.Record{}, errors.New("invalid config")
	}
	var cfg map[string]any
	if err := json.Unmarshal(rawConfig, &cfg); err != nil || cfg == nil {
		return storage.Record{}, errors.New("invalid config")
	}

	revision := 1
	if rawRev, ok := fields["revision"]; ok {
		rev, err := parseStrictInt(rawRev)
		if err != nil || rev < 1 {
			return storage.Record{}, errors.New("invalid revision")
		}
		revision = rev
	}

	creds := map[string]string{}
	if rawCreds, ok := fields["credentials"]; ok {
		credFields, _, err := parseJSONObject(rawCreds)
		if err != nil {
			return storage.Record{}, errors.New("invalid credentials")
		}
		for k, rawVal := range credFields {
			val, ok := parseJSONString(rawVal)
			if !ok {
				return storage.Record{}, errors.New("credential value must be string")
			}
			creds[k] = val
		}
	}

	return storage.Record{
		StorageID:    storageID,
		ProviderType: providerType,
		Name:         name,
		Config:       cfg,
		Revision:     revision,
		Credentials:  creds,
	}, nil
}

func requireString(fields map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := fields[key]
	if !ok {
		return "", false
	}
	return parseJSONString(raw)
}

func isJSONObjectBytes(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

func parseJSONObject(data []byte) (map[string]json.RawMessage, []string, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	tok, err := d.Token()
	if err != nil {
		return nil, nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, nil, errors.New("expected JSON object")
	}
	fields := make(map[string]json.RawMessage)
	var order []string
	for d.More() {
		keyTok, err := d.Token()
		if err != nil {
			return nil, nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, nil, errors.New("expected string key")
		}
		var val json.RawMessage
		if err := d.Decode(&val); err != nil {
			return nil, nil, err
		}
		if _, exists := fields[key]; !exists {
			order = append(order, key)
		}
		fields[key] = val
	}
	endTok, err := d.Token()
	if err != nil {
		return nil, nil, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, nil, errors.New("expected closing brace")
	}
	var trailing any
	if err := d.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, nil, errors.New("unexpected trailing data")
	}
	return fields, order, nil
}

func parseJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func parseStrictBool(raw json.RawMessage) (bool, bool) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

func parseStrictInt(raw json.RawMessage) (int, error) {
	return strconv.Atoi(string(bytes.TrimSpace(raw)))
}
