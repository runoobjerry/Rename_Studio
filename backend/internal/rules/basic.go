package rules

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	paddingModes    = []string{"number", "text"}
	paddingSides    = []string{"left", "right"}
	insertPositions = []string{"prefix", "suffix", "index", "before_text", "after_text"}
	deleteFromModes = []string{"position", "delimiter"}
	deleteEndModes  = []string{"count", "delimiter", "end"}
	userPositions   = []string{"prefix", "suffix", "replace"}
)

type paddingConfig struct {
	mode          string
	length        int
	fillCharacter string
	side          string
}

func compilePadding(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := paddingConfig{
		mode:          r.requiredEnum("mode", paddingModes),
		length:        r.requiredInt("length", 1, 255),
		fillCharacter: r.text("fill_character", "_", 1),
		side:          r.enum("side", "left", paddingSides),
	}
	if len(r.issues) != 0 {
		return nil, r.issues
	}
	return paddingRule(cfg), nil
}

func paddingRule(cfg paddingConfig) action {
	return func(name string, item itemContext) (string, error) {
		stem, extension := splitName(name, true, item.directory)
		if cfg.mode == "number" {
			return padASCIIDigits(stem, cfg.length) + extension, nil
		}
		padding := strings.Repeat(cfg.fillCharacter, max(0, cfg.length-utf8.RuneCountInString(stem)))
		if cfg.side == "right" {
			return stem + padding + extension, nil
		}
		return padding + stem + extension, nil
	}
}

func padASCIIDigits(stem string, width int) string {
	var out strings.Builder
	copied := 0
	for i := 0; i < len(stem); {
		if stem[i] < '0' || stem[i] > '9' {
			i++
			continue
		}
		start := i
		for i < len(stem) && stem[i] >= '0' && stem[i] <= '9' {
			i++
		}
		if pad := width - (i - start); pad > 0 {
			out.WriteString(stem[copied:start])
			for range pad {
				out.WriteByte('0')
			}
			out.WriteString(stem[start:i])
			copied = i
		}
	}
	if copied == 0 {
		return stem
	}
	out.WriteString(stem[copied:])
	return out.String()
}

type insertConfig struct {
	text      string
	position  string
	index     int
	fromRight bool
	anchor    string
}

func compileInsert(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := insertConfig{
		text:      r.requiredString("text", 255),
		position:  r.enum("position", "prefix", insertPositions),
		index:     r.integer("index", 1, 1, 255),
		fromRight: r.flag("from_right", false),
		anchor:    r.text("anchor", "", 255),
	}
	if len(r.issues) != 0 {
		return nil, r.issues
	}
	return insertRule(cfg), nil
}

func insertRule(cfg insertConfig) action {
	p := placement{cfg.position, cfg.index, cfg.fromRight}
	return func(name string, item itemContext) (string, error) {
		if cfg.text == "" {
			return name, nil
		}
		stem, extension := splitName(name, true, item.directory)
		if p.position == "before_text" || p.position == "after_text" {
			at := strings.Index(stem, cfg.anchor)
			if cfg.anchor == "" || at < 0 {
				return name, nil
			}
			if p.position == "after_text" {
				at += len(cfg.anchor)
			}
			return stem[:at] + cfg.text + stem[at:] + extension, nil
		}
		return p.apply(stem, cfg.text) + extension, nil
	}
}

type deleteConfig struct {
	fromMode          string
	fromPosition      int
	fromDelimiter     string
	untilMode         string
	untilCount        int
	untilDelimiter    string
	deleteCurrentName bool
	ignoreExtension   bool
	fromRight         bool
	keepDelimiters    bool
}

func compileDelete(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := deleteConfig{
		fromMode:          r.enum("from_mode", "position", deleteFromModes),
		fromPosition:      r.integer("from_position", 1, 1, 255),
		fromDelimiter:     r.text("from_delimiter", "", 255),
		untilMode:         r.enum("until_mode", "count", deleteEndModes),
		untilCount:        r.integer("until_count", 1, 1, 255),
		untilDelimiter:    r.text("until_delimiter", "", 255),
		deleteCurrentName: r.flag("delete_current_name", false),
		ignoreExtension:   r.flag("ignore_extension", true),
		fromRight:         r.flag("from_right", false),
		keepDelimiters:    r.flag("keep_delimiters", false),
	}
	r.forbidExtra()
	if len(r.issues) != 0 {
		return nil, r.issues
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
		start := gap(stem, cfg.fromPosition-1, false)
		searchFrom := start
		if cfg.fromMode == "delimiter" {
			start = strings.Index(stem, from)
			if from == "" || start < 0 {
				return name, nil
			}
			searchFrom = start + len(from)
			if cfg.keepDelimiters {
				start = searchFrom
			}
		}
		end := len(stem)
		switch cfg.untilMode {
		case "delimiter":
			match := strings.Index(stem[searchFrom:], until)
			if until == "" || match < 0 {
				return name, nil
			}
			end = searchFrom + match
			if !cfg.keepDelimiters {
				end += len(until)
			}
		case "count":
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

type userInputConfig struct {
	text            string
	position        string
	ignoreExtension bool
}

func compileUserInput(raw json.RawMessage) (action, []issue) {
	r := newObjectReader(raw)
	cfg := userInputConfig{
		text:            r.text("text", "", 0),
		position:        r.enum("position", "replace", userPositions),
		ignoreExtension: r.flag("ignore_extension", true),
	}
	r.forbidExtra()
	if len(r.issues) != 0 {
		return nil, r.issues
	}
	return userInputRule(cfg), nil
}

func userInputRule(cfg userInputConfig) action {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(cfg.text, "\r\n", "\n"), "\r", "\n"), "\n")
	p := placement{position: cfg.position}
	return func(name string, item itemContext) (string, error) {
		if item.index >= len(lines) || lines[item.index] == "" {
			return name, nil
		}
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		return p.apply(stem, lines[item.index]) + extension, nil
	}
}
