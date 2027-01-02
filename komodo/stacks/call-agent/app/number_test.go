package main

import "testing"

func TestNormalizeNumber(t *testing.T) {
	allowed := map[string]string{
		"030 1234567":       "+49301234567",
		"+49 (0)30 1234567": "+49301234567",
		"0049 89 123456-0":  "+49891234560",
		"0171 2345678":      "+491712345678",
		"0800 1234567":      "+498001234567",
		"0911 123456":       "+49911123456",
	}
	for in, want := range allowed {
		got, err := NormalizeNumber(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	blocked := []string{
		"110", "112", "115", "116117", "11833", "19222",
		"0900 1234567", "0180 5123456", "0137 1234567", "0700 1234567",
		"+43 1 2345678", "001 212 5550100", "1234567", "030 12a4567", "+49 112",
		"030123456789012345", "",
	}
	for _, in := range blocked {
		if got, err := NormalizeNumber(in); err == nil {
			t.Errorf("%q must be blocked, got %q", in, got)
		}
	}
}
