package commands

import (
	"testing"

	"github.com/umeabc/irohaiku-tg/internal/core"
)

func TestParseCountPrefix(t *testing.T) {
	cases := []struct {
		in    string
		count int
		rest  string
		bad   bool
	}{
		{"", 1, "", false},
		{"5", 5, "", false},
		{"5 r18", 5, "r18", false},
		{"r18", 1, "r18", false},
		{"r18 标签", 1, "r18 标签", false},
		{"9 foo bar", 9, "foo bar", false},
		{"10", 0, "", true},
		{"0", 0, "", true},
		{"11", 0, "", true},
		{"100", 0, "", true},
		{"@bot 3 r18", 3, "r18", false},
		{"abc 5", 1, "abc 5", false},
	}
	for _, c := range cases {
		count, rest, err := parseCountPrefix(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("parseCountPrefix(%q): expected error", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseCountPrefix(%q): unexpected error %v", c.in, err)
			continue
		}
		if count != c.count || rest != c.rest {
			t.Errorf("parseCountPrefix(%q) = %d, %q; want %d, %q", c.in, count, rest, c.count, c.rest)
		}
	}
}

func TestParseMediaCount(t *testing.T) {
	cases := []struct {
		name  string
		in    core.Input
		count int
		bad   bool
	}{
		{"telegram default", core.Input{Args: ""}, 1, false},
		{"telegram count", core.Input{Args: "9"}, 9, false},
		{"telegram max", core.Input{Args: "9"}, 9, false},
		{"telegram 10 rejected", core.Input{Args: "10"}, 0, true},
		{"telegram too large", core.Input{Args: "11"}, 0, true},
		{"telegram zero", core.Input{Args: "0"}, 0, true},
		{"bridge count ignored", core.Input{Args: "9", Bridge: true}, 1, false},
		{"bridge invalid ignored", core.Input{Args: "11", Bridge: true}, 1, false},
	}
	for _, c := range cases {
		count, err := parseMediaCount(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("%s: expected error", c.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
			continue
		}
		if count != c.count {
			t.Errorf("%s: count = %d; want %d", c.name, count, c.count)
		}
	}
}
