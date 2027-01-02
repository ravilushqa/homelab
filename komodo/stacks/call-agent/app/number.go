package main

import (
	"errors"
	"strings"
)

// NormalizeNumber returns the E.164 form of a German landline or mobile number.
// Everything else (emergency, short codes, premium, shared-cost, international)
// is rejected: this is an allowlist, not a blocklist.
func NormalizeNumber(raw string) (string, error) {
	n := strings.NewReplacer(" ", "", "-", "", "/", "", "(", "", ")", "", ".", "").Replace(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(n, "+49"):
		n = n[3:]
	case strings.HasPrefix(n, "0049"):
		n = n[4:]
	case strings.HasPrefix(n, "+"), strings.HasPrefix(n, "00"):
		return "", errors.New("international numbers are blocked")
	case strings.HasPrefix(n, "0"):
		n = n[1:]
	default:
		return "", errors.New("use the full number with area code (0... or +49...); short numbers are blocked")
	}
	n = strings.TrimPrefix(n, "0") // "+49 (0)30 ..."
	for _, r := range n {
		if r < '0' || r > '9' {
			return "", errors.New("number contains unsupported characters")
		}
	}
	if len(n) < 7 || len(n) > 13 {
		return "", errors.New("number has an implausible length")
	}
	switch {
	case n[0] >= '2' && n[0] <= '6': // geographic 02..06
	case strings.HasPrefix(n, "15"), strings.HasPrefix(n, "16"), strings.HasPrefix(n, "17"): // mobile
	case n[0] == '7' && n[1] != '0', n[0] == '8' && n[1] != '0', n[0] == '9' && n[1] != '0': // geographic 07..09 (not 0700, 0800, 0900)
	case strings.HasPrefix(n, "800"): // freephone
	case strings.HasPrefix(n, "32"):
	default:
		return "", errors.New("special-rate and service numbers are blocked")
	}
	return "+49" + n, nil
}
