package rules

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type deleteFromMode string

const (
	deleteFromPosition  deleteFromMode = "position"
	deleteFromDelimiter deleteFromMode = "delimiter"
)

type deleteUntilMode string

const (
	deleteUntilCount     deleteUntilMode = "count"
	deleteUntilDelimiter deleteUntilMode = "delimiter"
	deleteUntilEnd       deleteUntilMode = "end"
)

var (
	deleteFromModes  = []deleteFromMode{deleteFromPosition, deleteFromDelimiter}
	deleteUntilModes = []deleteUntilMode{deleteUntilCount, deleteUntilDelimiter, deleteUntilEnd}
)

type deleteConfig struct {
	fromMode          deleteFromMode
	fromPosition      int
	fromDelimiter     string
	untilMode         deleteUntilMode
	untilCount        int
	untilDelimiter    string
	deleteCurrentName bool
	ignoreExtension   bool
	fromRight         bool
	keepDelimiters    bool
}

func compileDelete(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, forbidExtra)
	cfg := deleteConfig{
		fromMode:          readEnum(r, "from_mode", deleteFromPosition, deleteFromModes),
		fromPosition:      r.integer("from_position", 1, 1, 255),
		fromDelimiter:     r.text("from_delimiter", "", 255),
		untilMode:         readEnum(r, "until_mode", deleteUntilCount, deleteUntilModes),
		untilCount:        r.integer("until_count", 1, 1, 255),
		untilDelimiter:    r.text("until_delimiter", "", 255),
		deleteCurrentName: r.flag("delete_current_name", false),
		ignoreExtension:   r.flag("ignore_extension", true),
		fromRight:         r.flag("from_right", false),
		keepDelimiters:    r.flag("keep_delimiters", false),
	}
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return deleteRule(cfg), nil
}

func deleteRule(cfg deleteConfig) action {
	from, until := cfg.fromDelimiter, cfg.untilDelimiter
	if cfg.fromRight {
		from, until = reverse(from), reverse(until)
	}
	return func(name string, item itemContext) (string, error) {
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		if cfg.deleteCurrentName {
			return extension, nil
		}
		if cfg.fromRight {
			stem = reverse(stem)
		}
		var start, searchFrom int
		if cfg.fromMode == deleteFromDelimiter {
			start = strings.Index(stem, from)
			if from == "" || start < 0 {
				return name, nil
			}
			searchFrom = start + len(from)
			if cfg.keepDelimiters {
				start = searchFrom
			}
		} else {
			start = gap(stem, cfg.fromPosition-1, false)
			searchFrom = start
		}
		end := len(stem)
		switch cfg.untilMode {
		case deleteUntilDelimiter:
			match := strings.Index(stem[searchFrom:], until)
			if until == "" || match < 0 {
				return name, nil
			}
			end = searchFrom + match
			if !cfg.keepDelimiters {
				end += len(until)
			}
		case deleteUntilCount:
			end = start + gap(stem[start:], cfg.untilCount, false)
		}
		result := stem[:start] + stem[end:]
		if cfg.fromRight {
			result = reverse(result)
		}
		return result + extension, nil
	}
}

func reverse(text string) string {
	chars := []rune(text)
	slices.Reverse(chars)
	return string(chars)
}
