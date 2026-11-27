package config

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

// A quoted value may span lines. Unquoted Windows paths retain backslashes.
// Expansion uses earlier bindings in this file, then the process environment.
var (
	binding       = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?(?:'([^']+)'|([^#=\s']+))[ \t]*=[ \t]*(?:'((?:\\'|[^'])*)'[ \t]*(?:#[^\n]*)?|"((?:\\"|[^"])*)"[ \t]*(?:#[^\n]*)?|([^"'\n][^\n]*)?)(?:\n|$)`)
	comment       = regexp.MustCompile(`\s+#.*$`)
	variable      = regexp.MustCompile(`\$\{([^}:]*)(?::-([^}]*))?\}`)
	singleEscapes = strings.NewReplacer(`\\`, `\`, `\'`, "'")
	doubleEscapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\'`, "'", `\n`, "\n", `\r`, "\r",
		`\t`, "\t", `\a`, "\a", `\b`, "\b", `\f`, "\f", `\v`, "\v")
)

func readEnv(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, errors.New(".env must be UTF-8")
	}
	input := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(data))
	raw, settings := map[string]string{}, map[string]string{}
	for input != "" {
		match := binding.FindStringSubmatch(input)
		if match == nil {
			_, input, _ = strings.Cut(input, "\n")
			continue
		}
		input = input[len(match[0]):]
		key := match[1] + match[2]
		value := singleEscapes.Replace(match[3]) + doubleEscapes.Replace(match[4]) +
			strings.TrimSpace(comment.ReplaceAllString(match[5], ""))
		value = variable.ReplaceAllStringFunc(value, func(token string) string {
			parts := variable.FindStringSubmatch(token)
			if v, ok := raw[parts[1]]; ok {
				return v
			}
			if v, ok := os.LookupEnv(parts[1]); ok {
				return v
			}
			return parts[2]
		})
		raw[key] = value
		settings[strings.ToUpper(key)] = value
	}
	return settings, nil
}
