package main

import (
	"fmt"
	"strconv"
	"strings"
)

// stringSliceFlag implements flag.Value for repeatable CLI flags.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

// parseKeyValueArg splits "key=value" into trimmed parts.
func parseKeyValueArg(raw string) (string, string, error) {
	idx := strings.IndexByte(raw, '=')
	if idx <= 0 || idx >= len(raw)-1 {
		return "", "", fmt.Errorf("expected <name>=<value>, got %q", raw)
	}
	k := strings.TrimSpace(raw[:idx])
	v := strings.TrimSpace(raw[idx+1:])
	if k == "" || v == "" {
		return "", "", fmt.Errorf("expected <name>=<value>, got %q", raw)
	}
	return k, v, nil
}

// ParseByteSize parses human sizes like "500MB", "2GiB", "1024", "64KB".
func ParseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return 0, fmt.Errorf("empty byte size")
	}

	units := []struct {
		suffix string
		mult   float64
	}{
		{"TIB", 1024 * 1024 * 1024 * 1024},
		{"TB", 1000 * 1000 * 1000 * 1000},
		{"GIB", 1024 * 1024 * 1024},
		{"GB", 1000 * 1000 * 1000},
		{"MIB", 1024 * 1024},
		{"MB", 1000 * 1000},
		{"KIB", 1024},
		{"KB", 1000},
		{"B", 1},
	}

	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			numStr := strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			val, err := strconv.ParseFloat(numStr, 64)
			if err != nil || val < 0 {
				return 0, fmt.Errorf("invalid byte size %q", raw)
			}
			return int64(val * u.mult), nil
		}
	}

	val, err := strconv.ParseInt(s, 10, 64)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	return val, nil
}

// ParseRate parses human transfer rates such as "2MB/s", "500KB/s", "10MiB/s".
func ParseRate(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	upper := strings.ToUpper(s)
	if strings.HasSuffix(upper, "/S") {
		s = strings.TrimSpace(s[:len(s)-2])
	} else if strings.HasSuffix(upper, "PS") && !strings.HasSuffix(upper, "BPS") {
		s = strings.TrimSpace(s[:len(s)-2])
	}
	return ParseByteSize(s)
}

// reorderArgs moves positional arguments (such as the URL) after flags so Go's
// flag.FlagSet parses "nexora download <url> --cap ..." and
// "nexora download --cap ... <url>" identically.
func reorderArgs(args []string, boolFlags map[string]bool) []string {
	var flags []string
	var positionals []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				continue
			}
			if !boolFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positionals = append(positionals, a)
	}
	return append(flags, positionals...)
}
