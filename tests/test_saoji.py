import sys, types, asyncio, importlib.util, random, time
from urllib.parse import urlparse


def mod(name, **attrs):
    m = types.ModuleType(name)
    for k, v in attrs.items():
        setattr(m, k, v)
    sys.modules[name] = m
    return m


class _Matcher:
    def handle(self, *a, **k):
        def deco(f):
            return f

        return deco


mod("nonebot", on_command=lambda *a, **k: _Matcher())
mod("nonebot.adapters")
mod("nonebot.adapters.telegram", Bot=object, Message=object)
mod("nonebot.adapters.telegram.event", MessageEvent=object)
mod("nonebot.adapters.telegram.exception", ActionFailed=Exception)
mark = lambda *a, **k: print("[log]", *a)
mod("nonebot.log", logger=types.SimpleNamespace(debug=mark, error=mark, warning=mark, info=mark))
mod("nonebot.params", CommandArg=lambda: None)

spec = importlib.util.spec_from_file_location("saoji", "/tmp/saoji.py")
saoji = importlib.util.module_from_spec(spec)
spec.loader.exec_module(saoji)


async def main():
    import httpx
    from collections import Counter

    print("primary weights:", Counter(saoji.source_order()[0] for _ in range(2000)))
    async with httpx.AsyncClient(
        timeout=saoji.PAGE_TIMEOUT, headers=saoji.BROWSER_HEADERS, follow_redirects=True
    ) as c:
        # Girl Atlas
        listing = await saoji._get(
            c,
            saoji.GIRLATLAS_LIST_URL,
            headers=saoji.GIRLATLAS_PAGE_HEADERS,
            timeout=saoji.PAGE_TIMEOUT,
        )
        albums = saoji.parse_atlas_albums(listing.text)
        print("girlatlas albums:", len(albums))
        for i in range(2):
            album = random.choice(albums)
            page = await saoji._get(
                c, album, headers=saoji.GIRLATLAS_PAGE_HEADERS, timeout=saoji.PAGE_TIMEOUT
            )
            imgs = saoji.parse_atlas_images(page.text)
            print("  album", album.split("=")[-1], "| imgs:", len(imgs), "| first:", imgs[0][:80] if imgs else None)

        # PixiBB
        first = await saoji._get(
            c, saoji.ALBUMS_URL, headers=saoji.PIXIBB_PAGE_HEADERS, timeout=saoji.PAGE_TIMEOUT
        )
        print("pixibb max_page", saoji.parse_max_page(first.text), "links", len(saoji.parse_post_links(first.text)))

        # Danryoku
        for name, path in (("cosplay", "/category/cosplay/"), ("taiwan", "/category/country/taiwan/")):
            page = await saoji._get(
                c,
                saoji.DANRYOKU_BASE + path,
                headers=saoji.DANRYOKU_PAGE_HEADERS,
                timeout=saoji.PAGE_TIMEOUT,
            )
            posts = saoji.parse_danryoku_posts(page.text)
            print(
                f"danryoku {name}: max_page={saoji.parse_danryoku_max_page(page.text)} posts={len(posts)}"
            )
            if posts:
                post = await saoji._get(
                    c, posts[0], headers=saoji.DANRYOKU_PAGE_HEADERS, timeout=saoji.PAGE_TIMEOUT
                )
                imgs = saoji.parse_danryoku_images(post.text)
                print("  first post imgs:", len(imgs), imgs[0][:90] if imgs else None)

        # 两个来源直接各取 2 次
        for src, fn in (
            ("pixibb", saoji.pick_pixibb_url),
            ("girlatlas", saoji.pick_girlatlas_url),
            ("danryoku", saoji.pick_danryoku_url),
        ):
            for i in range(2):
                t0 = time.monotonic()
                url = await fn(c)
                print(f"{src} pick #{i}: {url[:95]} ({time.monotonic()-t0:.1f}s)")

    # 总入口按权重随机 + 下载
    counts = {}
    for i in range(10):
        t0 = time.monotonic()
        url = await saoji.fetch_image_url()
        host = urlparse(url).hostname or "?"
        if host.endswith("girl-atlas.com"):
            key = "girl-atlas"
        elif host.endswith("danryoku.com"):
            key = "danryoku"
        else:
            key = "pixibb"
        counts[key] = counts.get(key, 0) + 1
        name, data = await saoji.download_image(url)
        print(f"fetch #{i}: {key} {name} {len(data)} bytes {time.monotonic()-t0:.1f}s")
    print("source counts:", counts)


asyncio.run(main())
