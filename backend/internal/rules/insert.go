package rules

import (
	"encoding/json"
	"strings"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type insertPosition string

const (
	insertPrefix     insertPosition = "prefix"
	insertSuffix     insertPosition = "suffix"
	insertIndex      insertPosition = "index"
	insertBeforeText insertPosition = "before_text"
	insertAfterText  insertPosition = "after_text"
)

var insertPositions = []insertPosition{
	insertPrefix,
	insertSuffix,
	insertIndex,
	insertBeforeText,
	insertAfterText,
}

type insertConfig struct {
	text      string
	position  insertPosition
	index     int
	fromRight bool
	anchor    string
}

func compileInsert(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, ignoreExtra)
	cfg := insertConfig{
		text:      r.requiredString("text", 255),
		position:  readEnum(r, "position", insertPrefix, insertPositions),
		index:     r.integer("index", 1, 1, 255),
		fromRight: r.flag("from_right", false),
		anchor:    r.text("anchor", "", 255),
	}
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return insertRule(cfg), nil
}

func insertRule(cfg insertConfig) action {
	return func(name string, item itemContext) (string, error) {
		if cfg.text == "" {
			return name, nil
		}
		stem, extension := splitName(name, true, item.directory)
		switch cfg.position {
		case insertBeforeText, insertAfterText:
			at := strings.Index(stem, cfg.anchor)
			if cfg.anchor == "" || at < 0 {
				return name, nil
			}
			if cfg.position == insertAfterText {
				at += len(cfg.anchor)
			}
			return stem[:at] + cfg.text + stem[at:] + extension, nil
		default:
			return placement{placementPosition(cfg.position), cfg.index, cfg.fromRight}.apply(stem, cfg.text) + extension, nil
		}
	}
}
