package telegram

import "testing"

func TestParseCommandText(t *testing.T) {
	cases := []struct {
		text, bot     string
		head, args    string
		ok            bool
	}{
		{"/start", "irohaiku_bot", "start", "", true},
		{"/danbooru 3 cat_ears", "irohaiku_bot", "danbooru", "3 cat_ears", true},
		{"/imgsearch@irohaiku_bot", "irohaiku_bot", "imgsearch", "", true},
		{"/imgsearch@other_bot", "irohaiku_bot", "", "", false},
		{"/搜图", "irohaiku_bot", "搜图", "", true},
		{"/搜图 参数", "irohaiku_bot", "搜图", "参数", true},
		{"hello", "irohaiku_bot", "", "", false},
		{"/", "irohaiku_bot", "", "", false},
		{"/imgsearch@irohaiku_bot a b", "irohaiku_bot", "imgsearch", "a b", true},
	}
	for _, c := range cases {
		h, a, ok := parseCommandText(c.text, c.bot)
		if ok != c.ok || h != c.head || a != c.args {
			t.Errorf("parseCommandText(%q) = %q,%q,%v; want %q,%q,%v", c.text, h, a, ok, c.head, c.args, c.ok)
		}
	}
}
