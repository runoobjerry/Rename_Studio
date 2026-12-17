package rules

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
)

type paddingMode string

const (
	paddingNumber paddingMode = "number"
	paddingText   paddingMode = "text"
)

type paddingSide string

const (
	paddingLeft  paddingSide = "left"
	paddingRight paddingSide = "right"
)

var (
	paddingModes = []paddingMode{paddingNumber, paddingText}
	paddingSides = []paddingSide{paddingLeft, paddingRight}
)

type paddingConfig struct {
	mode            paddingMode
	length          int
	fillCharacter   string
	side            paddingSide
	ignoreExtension bool
}

func compilePadding(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, ignoreExtra)
	cfg := paddingConfig{
		mode:            readRequiredEnum(r, "mode", paddingModes),
		length:          r.requiredInt("length", 1, 255),
		fillCharacter:   r.text("fill_character", "", 1),
		side:            readEnum(r, "side", paddingLeft, paddingSides),
		ignoreExtension: r.flag("ignore_extension", true),
	}
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	return paddingRule(cfg), nil
}

func paddingRule(cfg paddingConfig) action {
	return func(name string, item itemContext) (string, error) {
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		if cfg.mode == paddingNumber {
			return padASCIIDigits(stem, cfg.length) + extension, nil
		}
		padding := strings.Repeat(cfg.fillCharacter, max(0, cfg.length-utf8.RuneCountInString(stem)))
		if cfg.side == paddingRight {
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
			if copied == 0 {
				out.Grow(len(stem) + width)
			}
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
