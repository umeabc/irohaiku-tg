package sources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

func TestParseCosbooruArgs(t *testing.T) {
	count, tags, err := ParseCosbooruArgs("3 cat_ears cosplay")
	if err != nil || count != 3 || strings.Join(tags, ",") != "cat_ears,cosplay,rating:safe" {
		t.Errorf("got count=%d tags=%v err=%v", count, tags, err)
	}
	count, tags, err = ParseCosbooruArgs("")
	if err != nil || count != 1 || strings.Join(tags, ",") != "1girl,rating:safe" {
		t.Errorf("default: got count=%d tags=%v err=%v", count, tags, err)
	}
	count, tags, err = ParseCosbooruArgs("r18 rating:explicit")
	if err != nil || count != 1 || strings.Join(tags, ",") != "r18,rating:explicit" {
		t.Errorf("rating: got count=%d tags=%v err=%v", count, tags, err)
	}
	if _, _, err := ParseCosbooruArgs("99"); err == nil {
		t.Error("expected count error")
	}
}

func TestCosbooruRandomURL(t *testing.T) {
	u := cosbooruRandomURL([]string{"1girl", "rating:safe", "cat_ears"})
	if u != "https://cos.lycore.co/posts/random.json?tags=1girl+rating%3Asafe+cat_ears" {
		t.Errorf("unexpected random URL: %s", u)
	}
}

func TestNormalizeSource(t *testing.T) {
	cases := map[string]string{
		"https://i.pximg.net/img-original/img/2025/11/09/21/46/18/137287454_p0.jpg": "https://www.pixiv.net/artworks/137287454",
		"https://www.pixiv.net/member_illust.php?mode=medium&illust_id=123":         "https://www.pixiv.net/artworks/123",
		"https://twitter.com/a/status/1":                                            "https://twitter.com/a/status/1",
	}
	for in, want := range cases {
		if got := NormalizeSource(in); got != want {
			t.Errorf("NormalizeSource(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestDanbooruBlacklist(t *testing.T) {
	blocked := []string{
		"1girl solo yaoi",
		"scat",
		"1girl guro highres",
		"1girl furry",
		"YAOI",
	}
	for _, s := range blocked {
		if !danbooruIsBlacklisted(s) {
			t.Errorf("expected blacklisted: %q", s)
		}
	}
	allowed := []string{"", "1girl rating:safe", "guromanga", "yaoilover", "scatter", "furryart"}
	for _, s := range allowed {
		if danbooruIsBlacklisted(s) {
			t.Errorf("expected allowed: %q", s)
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

func TestBuildCosbooruCaption(t *testing.T) {
	post := CosbooruPost{
		ID:              31486,
		TagStringArtist: "alice bob",
		FileURL:         "https://cos.lycore.co/data/original/aa.jpg",
		TagString:       "1girl alice",
	}
	caption := BuildCosbooruCaption(post)
	for _, want := range []string{
		"图片地址：https://cos.lycore.co/posts/31486",
		"画师：alice, bob",
		"原图直链：https://cos.lycore.co/data/original/aa.jpg",
	} {
		if !strings.Contains(caption, want) {
			t.Errorf("caption missing %q: %q", want, caption)
		}
	}
	for _, bad := range []string{"Source", "原图地址", "source"} {
		if strings.Contains(caption, bad) {
			t.Errorf("caption should not contain %q: %q", bad, caption)
		}
	}
	empty := BuildCosbooruCaption(CosbooruPost{ID: 1})
	if !strings.Contains(empty, "画师：未知") || strings.Contains(empty, "原图直链") {
		t.Errorf("unexpected minimal caption: %q", empty)
	}
}

func TestFetchSetuPostSendsJSONBody(t *testing.T) {
	var (
		contentType string
		gotBody     map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		gotBody = nil
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":"","data":[{"pid":42,"uid":7,"r18":true,"aiType":1,"tags":["x"],"urls":{}}]}`))
	}))
	defer srv.Close()

	old := SetuAPIURL
	SetuAPIURL = srv.URL
	defer func() { SetuAPIURL = old }()

	item, err := FetchSetuPost(context.Background(), 1, 1, nil)
	if err != nil {
		t.Fatalf("FetchSetuPost error: %v", err)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q; want application/json", contentType)
	}
	if r18, _ := gotBody["r18"].(float64); r18 != 1 {
		t.Errorf("request r18 = %v; want 1", gotBody["r18"])
	}
	if gotBody["excludeAI"] != true {
		t.Errorf("request excludeAI = %v; want true", gotBody["excludeAI"])
	}
	if item.PID != 42 || !item.R18 {
		t.Errorf("unexpected item: %+v", item)
	}
}

func TestGetNotFoundFailsFast(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()

	_, err := Get(context.Background(), srv.URL+"/missing.jpg", nil, 2*time.Second)
	if err == nil {
		t.Fatal("expected error for 404")
	}
	if !IsHTTPNotFound(err) {
		t.Errorf("IsHTTPNotFound(%v) = false; want true", err)
	}
	if hits.Load() != 1 {
		t.Errorf("404 request count = %d; want 1 (no retry)", hits.Load())
	}
	if got := err.Error(); got != "请求失败：HTTP 404" {
		t.Errorf("error text = %q; want 请求失败：HTTP 404", got)
	}
}

func TestSaojiWeights(t *testing.T) {
	if len(saojiWeights) != 5 {
		t.Fatalf("unexpected source count: %v", saojiWeights)
	}
	names := map[string]float64{}
	for _, w := range saojiWeights {
		names[w.Name] = w.Weight
	}
	if _, ok := names["pixibb"]; ok {
		t.Error("pixibb should no longer be a /saoji source")
	}
	for _, name := range []string{"coserlab", "misskon", "danryoku", "girlatlas", "galleryepic"} {
		if names[name] != 0.2 {
			t.Errorf("unexpected weight for %s: %v (all: %v)", name, names[name], names)
		}
	}
	counts := map[string]int{}
	for i := 0; i < 4000; i++ {
		order := WeightedOrder(saojiWeights)
		if len(order) != 5 {
			t.Fatalf("unexpected order: %v", order)
		}
		counts[order[0]]++
	}
	for name, n := range counts {
		if n < 650 || n > 950 {
			t.Errorf("%s primary count out of range: %d", name, n)
		}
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

func TestMisskonParsers(t *testing.T) {
	body := `<img src="https://kul.misskon.com/uploads/2026/12/a.webp">` +
		`<img src="https://misskon.com/media/2026/12/b.jpg">` +
		`<img src="https://misskon.com/img/logo.png">` +
		`<img src="https://other.com/uploads/y.jpg">`
	imgs := parseMisskonImages(body)
	if len(imgs) != 2 || !strings.Contains(imgs[0], "kul.misskon.com") || !strings.Contains(imgs[1], "misskon.com/media") {
		t.Errorf("unexpected images: %v", imgs)
	}
}

func TestCoserLabParsers(t *testing.T) {
	body := `<img loading="lazy" src="https://autoselect.nian.nz/wp-content/2026/11/a-scaled.jpg" srcset="https://autoselect.nian.nz/wp-content/2026/11/a-scaled.jpg 2560w, https://autoselect.nian.nz/wp-content/2026/11/a-450x300.jpg 450w" />` +
		`<img data-src="https://autoselect.nian.nz/wp-content/2026/11/b.webp">` +
		`<img src="https://images.example.com/wp-content/x.jpg">` +
		`<img src="https://coserlab.io/wp-content/uploads/c.png">` +
		`<img src="https://autoselect.nian.nz/logo.png">` +
		`<img src="https://autoselect.nian.nz/wp-content/2026/11/a-scaled.jpg">`
	imgs := parseCoserLabImages(body)
	if len(imgs) != 3 ||
		imgs[0] != "https://autoselect.nian.nz/wp-content/2026/11/a-scaled.jpg" ||
		imgs[1] != "https://autoselect.nian.nz/wp-content/2026/11/b.webp" ||
		imgs[2] != "https://coserlab.io/wp-content/uploads/c.png" {
		t.Errorf("unexpected images: %v", imgs)
	}
}

func TestCosWeights(t *testing.T) {
	if len(cosWeights) != 6 {
		t.Fatalf("unexpected cos source count: %v", cosWeights)
	}
	names := map[string]float64{}
	for _, w := range cosWeights {
		names[w.Name] = w.Weight
	}
	for _, name := range []string{"jkapi", "pandadiu", "cosz", "a2cy", "pangcy", "yituyu"} {
		if diff := names[name] - 1.0/6.0; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("unexpected weight for %s: %v (all: %v)", name, names[name], names)
		}
	}
	counts := map[string]int{}
	for i := 0; i < 4000; i++ {
		order := WeightedOrder(cosWeights)
		if len(order) != 6 {
			t.Fatalf("unexpected order: %v", order)
		}
		counts[order[0]]++
	}
	for name, n := range counts {
		if n < 520 || n > 820 {
			t.Errorf("%s primary count out of range: %d", name, n)
		}
	}
}

func TestJkWeights(t *testing.T) {
	if len(jkWeights) != 3 {
		t.Fatalf("unexpected jk source count: %v", jkWeights)
	}
	names := map[string]float64{}
	for _, w := range jkWeights {
		names[w.Name] = w.Weight
	}
	for _, name := range []string{"cosz", "jkrs", "yituyu"} {
		if diff := names[name] - 1.0/3.0; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("unexpected weight for %s: %v (all: %v)", name, names[name], names)
		}
	}
	counts := map[string]int{}
	for i := 0; i < 4000; i++ {
		order := WeightedOrder(jkWeights)
		if len(order) != 3 {
			t.Fatalf("unexpected order: %v", order)
		}
		counts[order[0]]++
	}
	for name, n := range counts {
		if n < 1150 || n > 1520 {
			t.Errorf("%s primary count out of range: %d", name, n)
		}
	}
}

func TestPangcyParsers(t *testing.T) {
	content := `<p><img title="胖次元 1" src="https://pangcy.net/wp-content/uploads/2026/11/a.jpg" srcset="https://pangcy.net/wp-content/uploads/2026/11/a.jpg 790w" /></p>` +
		`<p><img src="http://www.imgpanpan.vip/wp-content/uploads/2026/11/b.jpg" /></p>` +
		`<p><img src="https://pangcy.net/wp-content/themes/x/thumb.png" /></p>` +
		`<p><img src="https://other.com/wp-content/uploads/c.jpg" /></p>`
	imgs := parsePangcyImages(content)
	if len(imgs) != 2 ||
		imgs[0] != "https://pangcy.net/wp-content/uploads/2026/11/a.jpg" ||
		imgs[1] != "http://www.imgpanpan.vip/wp-content/uploads/2026/11/b.jpg" {
		t.Errorf("unexpected pangcy images: %v", imgs)
	}
	body := []byte(" <br /> <b>Warning</b>: something<br />\n[{\"id\":1,\"categories\":[8]}]")
	trimmed := trimJSONArray(body)
	if trimmed[0] != '[' {
		t.Errorf("trimJSONArray did not trim warning: %q", trimmed[:40])
	}
	if !containsInt([]int{8, 124}, PangcyExcludeCat) || containsInt([]int{8}, PangcyExcludeCat) {
		t.Error("containsInt mismatch")
	}
}

func TestYituyuParsers(t *testing.T) {
	listing := `<a href="https://www.yituyu.com/gallery/16498/">x</a>` +
		`<a href="/gallery/16645/">y</a>` +
		`<a href="https://www.yituyu.com/gallery/16498/">dup</a>` +
		`<a href="https://www.yituyu.com/tag/46/p2/">2</a>`
	galleries := parseYituyuGalleries(listing)
	if len(galleries) != 2 || galleries[0] != "16498" || galleries[1] != "16645" {
		t.Errorf("unexpected galleries: %v", galleries)
	}
	if got := yituyuTagURL(46, 1); got != "https://www.yituyu.com/tag/46/" {
		t.Errorf("tag url p1: %s", got)
	}
	if got := yituyuTagURL(424, 3); got != "https://www.yituyu.com/tag/424/p3/" {
		t.Errorf("tag url p3: %s", got)
	}
	if got := yituyuGalleryURL("16498"); got != "https://www.yituyu.com/gallery/16498/" {
		t.Errorf("gallery url: %s", got)
	}
	page := `<div class="gallerypic">` +
		`<img data-img="https://img.yituyu.com/pic/16498/01_a.jpg" data-src="https://img.yituyu.com/pic/16498/01_a.jpg" src="https://img.yituyu.com/pic/16498/01_a.jpg">` +
		`<img data-img="https://img.yituyu.com/pic/16498/02_b.jpg" data-src="https://img.yituyu.com/pic/16498/02_b.jpg" src="https://css.yituyu.com/static/images/pbg.png">` +
		`<img src="https://css.yituyu.com/static/logo.png">` +
		`</div>` +
		`<div class="other"><img src="https://img.yituyu.com/pic/15173/cover.jpg"></div>`
	imgs := parseYituyuImages(page)
	if len(imgs) != 2 ||
		imgs[0] != "https://img.yituyu.com/pic/16498/01_a.jpg" ||
		imgs[1] != "https://img.yituyu.com/pic/16498/02_b.jpg" {
		t.Errorf("unexpected yituyu images: %v", imgs)
	}
}

func TestGalleryEpicParsers(t *testing.T) {
	listing := `<a href="/zh/cosplay/11175">a</a><a href="/zh/cosplay/11174">b</a>` +
		`<a href="/zh/cosplay/11175">dup</a>` +
		`<a href="/zh/cosplays/2">2</a><a href="/zh/cosplays/373">373</a>`
	ids := parseGalleryEpicIDs(listing)
	if len(ids) != 2 || ids[0] != "11175" || ids[1] != "11174" {
		t.Errorf("unexpected ids: %v", ids)
	}
	if max := parseGalleryEpicMaxPage(listing); max != 373 {
		t.Errorf("max page = %d; want 373", max)
	}
	post := `<img src="https://static.galleryepic.xyz/image/add4ecd2-baff-40c8-bef2-b3c8ab44a5bf" alt="x photo 1 of 2">` +
		`<img src="https://static.galleryepic.xyz/image/avatar/e885942a-cc43-4086-be02-fae6530bc750" alt="avatar">` +
		`<script>self.__next_f.push([1,"{\"images\":[\"add4ecd2-baff-40c8-bef2-b3c8ab44a5bf\",\"33aabe5e-51f5-428a-8622-40c7d5873690\"]}"])</script>`
	imgs := parseGalleryEpicImages(post)
	if len(imgs) != 2 ||
		imgs[0] != "https://static.galleryepic.xyz/image/add4ecd2-baff-40c8-bef2-b3c8ab44a5bf" ||
		imgs[1] != "https://static.galleryepic.xyz/image/33aabe5e-51f5-428a-8622-40c7d5873690" {
		t.Errorf("unexpected galleryepic images: %v", imgs)
	}
	fallback := `<img src="https://static.galleryepic.xyz/image/add4ecd2-baff-40c8-bef2-b3c8ab44a5bf">` +
		`<img src="https://static.galleryepic.xyz/image/avatar/e885942a-cc43-4086-be02-fae6530bc750">`
	// Fallback regex only matches /image/<uuid>, so the avatar path is excluded.
	imgs = parseGalleryEpicImages(fallback)
	if len(imgs) != 1 || !strings.HasSuffix(imgs[0], "add4ecd2-baff-40c8-bef2-b3c8ab44a5bf") {
		t.Errorf("unexpected fallback images: %v", imgs)
	}
}

func TestA2cyParsers(t *testing.T) {
	listing := `<a href="/phone/list/cos/2506.html">x</a>` +
		`<a href="/acg/cos/cosplay/2023-12-21/1834.html">y</a>` +
		`<a href="/phone/list/cos/2506.html">dup</a>` +
		`<a href="/acg/cos/index_2.html">2</a>` +
		`<a href="/phone/list/pic/2020-07-03/1034.html">pic</a>`
	posts := parseA2cyPosts(listing)
	if len(posts) != 2 ||
		posts[0] != CosA2cyBase+"/acg/cos/cosplay/2023-12-21/1834.html" ||
		posts[1] != CosA2cyBase+"/phone/list/cos/2506.html" {
		t.Errorf("unexpected posts: %v", posts)
	}
	if max := regexIntMax(cosA2cyPageRe, listing); max != 2 {
		t.Errorf("max page = %d; want 2", max)
	}

	phone := `<div class="imgBox">` +
		`<p><img src="/d/file/phone/list/cos/2026-12-18/a.jpg" /></p>` +
		`<p><img class="lazy" data-loadsrc="/d/file/phone/list/cos/2026-12-18/b.webp" /></p>` +
		`<img src="//a2cy.com/d/file/phone/list/cos/2026-12-18/c.png">` +
		`<img src="https://pic.yupoo.com/pushfriends/x.jpg">` +
		`<img src="/skin/default/cyz/images/logo.png">` +
		`<img src="/d/file/phone/list/cos/2026-12-18/a.jpg">` +
		`</div>` +
		`<div class="check-ranking"><img data-loadsrc="/d/file/rec.jpg"></div>`
	imgs := parseA2cyImages(phone)
	if len(imgs) != 3 ||
		imgs[0] != "https://a2cy.com/d/file/phone/list/cos/2026-12-18/a.jpg" ||
		imgs[1] != "https://a2cy.com/d/file/phone/list/cos/2026-12-18/b.webp" ||
		imgs[2] != "https://a2cy.com/d/file/phone/list/cos/2026-12-18/c.png" {
		t.Errorf("unexpected phone images: %v", imgs)
	}

	old := `<div class="cy_cosCon"><h1>x</h1>` +
		`<div class="w maxImg tc"><p><img src="/d/file/phone/list/cos/2023-12-21/a.jpg"></p>` +
		`<p><img class="lazy" data-loadsrc="/d/file/phone/list/cos/2023-12-21/b.jpg"></p>` +
		`<p><img src="https://pic.yupoo.com/pushfriends/x.jpg"></p></div>` +
		`<div class="w"><div class="cy_ranking"><img data-loadsrc="/d/file/phone/list/cos/2020-06-08/rec.jpg"></div></div>` +
		`</div><div class="cy_indexSidebar"><img src="/d/file/phone/list/cos/2023-06-30/side.jpg"></div>`
	imgs = parseA2cyImages(old)
	if len(imgs) != 2 ||
		imgs[0] != "https://a2cy.com/d/file/phone/list/cos/2023-12-21/a.jpg" ||
		imgs[1] != "https://a2cy.com/d/file/phone/list/cos/2023-12-21/b.jpg" {
		t.Errorf("unexpected old images: %v", imgs)
	}
}
