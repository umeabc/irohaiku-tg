package sources

import (
	"strings"
	"testing"
)

func TestParseDanbooruArgs(t *testing.T) {
	count, tags, err := ParseDanbooruArgs("3 cat_ears blue_sky")
	if err != nil || count != 3 || strings.Join(tags, ",") != "cat_ears,blue_sky,rating:safe" {
		t.Errorf("got count=%d tags=%v err=%v", count, tags, err)
	}
	count, tags, err = ParseDanbooruArgs("1girl rating:explicit")
	if err != nil || count != 1 || len(tags) != 2 || tags[1] != "rating:explicit" {
		t.Errorf("got count=%d tags=%v err=%v", count, tags, err)
	}
	if _, _, err := ParseDanbooruArgs("99"); err == nil {
		t.Error("expected count error")
	}
}

func TestNormalizeSource(t *testing.T) {
	cases := map[string]string{
		"https://i.pximg.net/img-original/img/2025/11/09/21/46/18/137287454_p0.jpg": "https://www.pixiv.net/artworks/137287454",
		"https://www.pixiv.net/member_illust.php?mode=medium&illust_id=123":        "https://www.pixiv.net/artworks/123",
		"https://twitter.com/a/status/1":                                            "https://twitter.com/a/status/1",
	}
	for in, want := range cases {
		if got := NormalizeSource(in); got != want {
			t.Errorf("NormalizeSource(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestParseSetuArgs(t *testing.T) {
	r18, ai, tags, err := ParseSetuArgs("r18=2 aiType=0 foo bar")
	if err != nil || r18 != 2 || ai != 0 || len(tags) != 2 {
		t.Errorf("got r18=%d ai=%d tags=%v err=%v", r18, ai, tags, err)
	}
	r18, _, _, err = ParseSetuArgs("r18")
	if err != nil || r18 != 1 {
		t.Errorf("bare r18 should mean 1, got %d err=%v", r18, err)
	}
	if _, _, _, err := ParseSetuArgs("r18=9"); err == nil {
		t.Error("expected r18 range error")
	}
	if _, _, _, err := ParseSetuArgs("a b c d"); err == nil {
		t.Error("expected too many tags error")
	}
}

func TestBuildSetuCaptionTruncates(t *testing.T) {
	tags := make([]string, 200)
	for i := range tags {
		tags[i] = strings.Repeat("t", 10)
	}
	post := &SetuItem{PID: 1, UID: 2, Tags: tags}
	cap := BuildSetuCaption(post)
	if len([]rune(cap)) > SetuCaptionMax {
		t.Errorf("caption too long: %d runes", len([]rune(cap)))
	}
	if !strings.Contains(cap, "PID: <a href=\"https://www.pixiv.net/artworks/1\">1</a>") {
		t.Errorf("missing PID link: %q", cap[:80])
	}
}

func TestPixibbParsers(t *testing.T) {
	html := `<h2 class="post-title border-effect"><a href="https://cosplay.pixibb.com/a/">A</a></h2>` +
		`<h2 class="post-title"><a href="https://hub.pixibb.com/x/">B</a></h2>`
	links := parsePixibbPostLinks(html)
	if len(links) != 1 || links[0] != "https://cosplay.pixibb.com/a/" {
		t.Errorf("unexpected links: %v", links)
	}
	article := `<article id="post-1" class="post-details category-ai-lookbook tag-aigirl">`
	cats, tags, ok := parsePixibbArticle(article)
	if !ok || !cats["ai-lookbook"] || !tags["aigirl"] {
		t.Errorf("unexpected article parse: %v %v %v", cats, tags, ok)
	}
	if skip := checkPixibbPost(cats, tags); skip == "" {
		t.Error("expected AI post to be skipped")
	}
	body := `<div class="entry-content"><img src="https://x.pixibb.com/a.jpg"><img data-src="https://x.pixibb.com/b.webp"></div><div id="post-tags"></div>`
	imgs := parsePixibbImages(body)
	if len(imgs) != 2 {
		t.Errorf("unexpected images: %v", imgs)
	}
}

func TestDanryokuParsers(t *testing.T) {
	html := `<h2 class="gb-headline gb-headline-1 gb-headline-text"><a href="https://danryoku.com/post-1/">x</a></h2>` +
		`<h2 class="gb-headline"><a href="https://danryoku.com/category/cosplay/">c</a></h2>`
	posts := parseDanryokuPosts(html)
	if len(posts) != 1 || posts[0] != "https://danryoku.com/post-1/" {
		t.Errorf("unexpected posts: %v", posts)
	}
	body := `<div id="post-content"><img data-lazy-src="https://img.danryoku.com/a.webp"><img src="https://img.danryoku.com/b.jpg"></div><div id="tag"></div>`
	imgs := parseDanryokuImages(body)
	if len(imgs) != 2 {
		t.Errorf("unexpected images: %v", imgs)
	}
}

func TestAtlasParsers(t *testing.T) {
	html := `<a href="/album?id=0123456789abcdef01234567">x</a><a href="/album?id=0123456789abcdef01234567">y</a>`
	albums := parseAtlasAlbums(html)
	if len(albums) != 1 || albums[0] != "https://www.girl-atlas.com/album?id=0123456789abcdef01234567" {
		t.Errorf("unexpected albums: %v", albums)
	}
	body := `<img data-src="/static/albums/2026/12/x/000-a.jpg!sml"><img data-src="/static/albums/2026/12/x/001-b.jpg!lrg">`
	imgs := parseAtlasImages(body)
	if len(imgs) != 2 || !strings.HasSuffix(imgs[0], "!lrg") || !strings.HasSuffix(imgs[1], "!lrg") {
		t.Errorf("unexpected images: %v", imgs)
	}
}
