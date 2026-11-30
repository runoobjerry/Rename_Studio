package rules

import (
	"encoding/json"
	"strings"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

var userPositions = []placementPosition{placePrefix, placeSuffix, placeReplace}

type userInputConfig struct {
	text            string
	position        placementPosition
	ignoreExtension bool
}

func compileUserInput(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, forbidExtra)
	cfg := userInputConfig{
		text:            r.text("text", "", 0),
		position:        readEnum(r, "position", placeReplace, userPositions),
		ignoreExtension: r.flag("ignore_extension", true),
	}
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return userInputRule(cfg), nil
}

var lineEndingReplacer = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func userInputRule(cfg userInputConfig) action {
	lines := strings.Split(lineEndingReplacer.Replace(cfg.text), "\n")
	p := placement{position: cfg.position}
	return func(name string, item itemContext) (string, error) {
		if item.index >= len(lines) || lines[item.index] == "" {
			return name, nil
		}
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		return p.apply(stem, lines[item.index]) + extension, nil
	}
}
