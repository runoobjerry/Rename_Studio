package rules

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

const (
	maxConfigInteger   = 99_999_999
	maxSequenceInteger = 1<<53 - 1
)

type numberingSystem string

const (
	systemDecimal    numberingSystem = "decimal"
	systemAlphabetic numberingSystem = "alphabetic"
	systemRoman      numberingSystem = "roman"
	systemMusic      numberingSystem = "music"
	systemChinese    numberingSystem = "chinese"
)

var (
	numberingSystems   = []numberingSystem{systemDecimal, systemAlphabetic, systemRoman, systemMusic, systemChinese}
	serializePositions = []placementPosition{placePrefix, placeSuffix, placeIndex, placeReplace}
)

type bounds struct{ min, max int64 }

var sequenceBounds = map[numberingSystem]bounds{
	systemDecimal:    {-maxSequenceInteger, maxSequenceInteger},
	systemAlphabetic: {1, maxSequenceInteger},
	systemRoman:      {1, 3999},
	systemMusic:      {1, 120},
	systemChinese:    {1, 9999},
}

type serializeConfig struct {
	numberingSystem numberingSystem
	start           int
	repeat          int
	step            int
	resetEvery      *int
	padLength       *int
	position        placementPosition
	index           int
	fromRight       bool
	ignoreExtension bool
}

func compileSerialize(raw json.RawMessage) (action, []fault.ValidationIssue) {
	r := newObjectReader(raw, forbidExtra)
	cfg := serializeConfig{
		numberingSystem: readEnum(r, "numbering_system", systemDecimal, numberingSystems),
		start:           r.integer("start", 1, -maxConfigInteger, maxConfigInteger),
		repeat:          r.integer("repeat", 1, 1, maxConfigInteger),
		step:            r.integer("step", 1, -maxConfigInteger, maxConfigInteger),
		resetEvery:      r.nullableInt("reset_every", 1, maxConfigInteger),
		padLength:       r.nullableInt("pad_length", 1, 255),
		position:        readEnum(r, "position", placePrefix, serializePositions),
		index:           r.integer("index", 1, 1, 255),
		fromRight:       r.flag("from_right", false),
		ignoreExtension: r.flag("ignore_extension", true),
	}
	if issues := r.finish(); len(issues) != 0 {
		return nil, issues
	}
	if problem := validateSerialize(cfg); problem != nil {
		return nil, []fault.ValidationIssue{*problem}
	}
	return serializeRule(cfg), nil
}

func validateSerialize(cfg serializeConfig) *fault.ValidationIssue {
	limits := sequenceBounds[cfg.numberingSystem]
	start := int64(cfg.start)
	if start < limits.min || start > limits.max {
		return &fault.ValidationIssue{
			Type: "serialize_start_out_of_range", Loc: []any{},
			Msg: fmt.Sprintf("Start must be between %d and %d", limits.min, limits.max),
			Ctx: map[string]any{"min": limits.min, "max": limits.max},
		}
	}
	if cfg.padLength != nil && cfg.numberingSystem != systemDecimal {
		return &fault.ValidationIssue{Type: "serialize_padding_unsupported", Loc: []any{}, Msg: "Padding requires decimal digits"}
	}
	return nil
}

func serializeRule(cfg serializeConfig) action {
	limits := sequenceBounds[cfg.numberingSystem]
	start, step := int64(cfg.start), int64(cfg.step)
	pad := 0
	if cfg.padLength != nil {
		pad = *cfg.padLength
	}
	p := placement{cfg.position, cfg.index, cfg.fromRight}
	return func(name string, item itemContext) (string, error) {
		offset := item.index
		if cfg.resetEvery != nil {
			offset %= *cfg.resetEvery
		}
		group := int64(offset / cfg.repeat)
		// Check the bound before multiplication, including for very large indexes.
		if step > 0 && group > (limits.max-start)/step || step < 0 && group > (start-limits.min)/-step {
			return "", &fault.Error{Code: fault.RuleConfiguration, Message: "Generated sequence number is outside the supported range",
				Details: map[string]any{
					"rule_type": "serialize", "reason": "SERIALIZE_NUMBER_OUT_OF_RANGE",
					"params": map[string]any{"item": item.index + 1, "min": limits.min, "max": limits.max},
				}}
		}
		serial := formatSequence(cfg.numberingSystem, start+group*step, pad)
		stem, extension := splitName(name, cfg.ignoreExtension, item.directory)
		return p.apply(stem, serial) + extension, nil
	}
}

func formatSequence(system numberingSystem, n int64, pad int) string {
	switch system {
	case systemDecimal:
		text := strconv.FormatInt(n, 10)
		zeros := strings.Repeat("0", max(0, pad-len(text)))
		if n < 0 {
			return "-" + zeros + text[1:]
		}
		return zeros + text
	case systemAlphabetic:
		// a is the zero digit. Subtract one only once to map 1 to a.
		v := n - 1
		var buf [12]byte // 12 base-26 digits cover the largest supported value.
		i := len(buf)
		for {
			i--
			buf[i] = 'a' + byte(v%26)
			v /= 26
			if v == 0 {
				return string(buf[i:])
			}
		}
	case systemRoman:
		return roman(n)
	case systemMusic:
		notes := [...]string{"C", "C#", "D", "D#", "E", "F", "F#", "G", "G#", "A", "A#", "B"}
		return notes[(n-1)%12] + strconv.FormatInt((n-1)/12, 10)
	default: // systemChinese
		return chinese(n)
	}
}

func roman(n int64) string {
	symbols := [...]struct {
		value  int64
		symbol string
	}{
		{1000, "M"}, {900, "CM"}, {500, "D"}, {400, "CD"}, {100, "C"},
		{90, "XC"}, {50, "L"}, {40, "XL"}, {10, "X"}, {9, "IX"},
		{5, "V"}, {4, "IV"}, {1, "I"},
	}
	var output strings.Builder
	for _, part := range symbols {
		output.WriteString(strings.Repeat(part.symbol, int(n/part.value)))
		n %= part.value
	}
	return output.String()
}

func chinese(n int64) string {
	digits := [...]rune{'零', '一', '二', '三', '四', '五', '六', '七', '八', '九'}
	units := [...]string{"千", "百", "十", ""}
	var output strings.Builder
	var pendingZero bool
	divisor := int64(1000)
	for _, unit := range units {
		digit := n / divisor
		n %= divisor
		divisor /= 10
		if digit == 0 {
			pendingZero = output.Len() != 0
			continue
		}
		if pendingZero {
			output.WriteRune(digits[0])
			pendingZero = false
		}
		output.WriteRune(digits[digit])
		output.WriteString(unit)
	}
	return output.String()
}
