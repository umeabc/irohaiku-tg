package commands

import "testing"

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
		{"10 foo bar", 10, "foo bar", false},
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
