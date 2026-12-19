"""CoserLab / MissKON / Girl Atlas / Danryoku / GalleryEpic 随机图插件（隐藏命令）

用法：
  /saoji <数量>    发送多张（1~9），如 /saoji 5；图片始终带 spoiler

来源与权重（每次随机）：
  - CoserLab（1/5）：coserlab.io 的 WordPress REST API 随机页 → 随机文章 → 正文随机图片
  - MissKON（1/5）：misskon.com 的 WordPress REST API 随机页 → 随机文章 → 正文随机图片
  - Girl Atlas（1/5）：www.girl-atlas.com/daily-updates 随机相册 → 页内随机一张大图
  - Danryoku（1/5）：danryoku.com 的 cosplay / japan / china / korea / taiwan 分类
  - GalleryEpic（1/5）：galleryepic.com/zh/cosplays/1 图集列表 → 随机图集 → 内嵌 images 随机一张
    随机分类 → 随机页 → 随机文章 → 正文随机一张图

实现要点：
  - 首选来源失败时自动用另一个来源兜底
  - 图片在内存中下载后直接上传 Telegram，不落盘
  - 仅用 on_command 注册，不写入 Telegram 命令菜单，也不在 /help 中展示
"""
from __future__ import annotations

import asyncio
import random
import re
import time
from urllib.parse import urlencode, urlparse

import httpx
from nonebot import on_command
from nonebot.adapters.telegram import Bot
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.adapters.telegram.exception import ActionFailed
from nonebot.log import logger
from nonebot.params import CommandArg

GIRLATLAS_BASE = "https://www.girl-atlas.com"
GIRLATLAS_LIST_URL = GIRLATLAS_BASE + "/daily-updates"
DANRYOKU_BASE = "https://danryoku.com"
MISSKON_BASE = "https://misskon.com"
MISSKON_POSTS_URL = MISSKON_BASE + "/wp-json/wp/v2/posts"
MISSKON_PER_PAGE = 20
COSERLAB_BASE = "https://coserlab.io"
COSERLAB_POSTS_URL = COSERLAB_BASE + "/wp-json/wp/v2/posts"
COSERLAB_PER_PAGE = 20
GALLERYEPIC_BASE = "https://galleryepic.com"
GALLERYEPIC_STATIC = "https://static.galleryepic.xyz"
DANRYOKU_CATEGORY_PATHS = [
    "/category/cosplay/",
    "/category/country/japan/",
    "/category/country/china/",
    "/category/country/korea/",
    "/category/country/taiwan/",
]

# 来源权重（总和为 1）：五个来源各 20%
SOURCE_WEIGHTS: tuple[tuple[str, float], ...] = (
    ("coserlab", 0.2),
    ("misskon", 0.2),
    ("girlatlas", 0.2),
    ("danryoku", 0.2),
    ("galleryepic", 0.2),
)

BROWSER_UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)
BROWSER_HEADERS = {"User-Agent": BROWSER_UA}
GIRLATLAS_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": GIRLATLAS_BASE + "/",
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
GIRLATLAS_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": GIRLATLAS_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
DANRYOKU_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": DANRYOKU_BASE + "/",
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
DANRYOKU_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": DANRYOKU_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
MISSKON_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": MISSKON_BASE + "/",
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
MISSKON_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": MISSKON_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
COSERLAB_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": COSERLAB_BASE + "/",
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
COSERLAB_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": COSERLAB_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
GALLERYEPIC_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": GALLERYEPIC_BASE + "/",
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
GALLERYEPIC_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": GALLERYEPIC_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
IMAGE_EXTS = {"jpg", "jpeg", "png", "webp", "gif"}
MAX_COUNT = 9
SEND_INTERVAL = 1.0


def parse_count(text: str) -> int:
    """解析可选的前置数量参数：/saoji 5 -> 5。"""
    tokens = text.split()
    if tokens and tokens[0].startswith("@"):
        tokens = tokens[1:]
    if tokens and tokens[0].isdigit():
        count = int(tokens[0])
        if count < 1 or count > MAX_COUNT:
            raise ValueError(f"数量需要在 1 到 {MAX_COUNT} 之间")
        return count
    return 1

ATTEMPTS = 3
PAGE_TIMEOUT = httpx.Timeout(25.0, connect=6.0)
IMAGE_TIMEOUT = httpx.Timeout(60.0, connect=8.0)
MIN_INTERVAL = 1.0
MAX_PAGE_TRIES = 3  # Danryoku / Girl Atlas 最多换几个列表页
MAX_ATLAS_ALBUMS = 4  # Girl Atlas 最多换几个相册
MAX_DANRYOKU_POSTS = 6  # Danryoku 每页最多检查几篇文章

_lock = asyncio.Lock()
_last = 0.0


async def _get(
    client: httpx.AsyncClient,
    url: str,
    *,
    headers: dict[str, str],
    timeout: httpx.Timeout,
) -> httpx.Response:
    """带重试的 GET，返回 200 响应；否则抛 RuntimeError。"""
    last: Exception | None = None
    for attempt in range(ATTEMPTS):
        try:
            resp = await client.get(url, headers=headers, timeout=timeout)
            if resp.status_code == 200:
                return resp
            last = RuntimeError(f"HTTP {resp.status_code}")
        except httpx.HTTPError as e:
            last = e
        if attempt + 1 < ATTEMPTS:
            await asyncio.sleep(0.5)
    raise RuntimeError(f"请求失败：{last}")


def source_order() -> list[str]:
    """按权重不放回抽取来源顺序：第一个为首选，其余为兜底顺序。"""
    remaining = list(SOURCE_WEIGHTS)
    order: list[str] = []
    while remaining:
        r = random.random() * sum(w for _, w in remaining)
        acc = 0.0
        chosen = remaining[-1][0]
        for name, w in remaining:
            acc += w
            if r < acc:
                chosen = name
                break
        order.append(chosen)
        remaining = [(n, w) for n, w in remaining if n != chosen]
    return order


# ---------------- Girl Atlas ----------------
def parse_atlas_albums(html: str) -> list[str]:
    """从列表页提取相册链接。"""
    albums: list[str] = []
    for album_id in re.findall(r"album\?id=([0-9a-f]{24})", html):
        url = f"{GIRLATLAS_BASE}/album?id={album_id}"
        if url not in albums:
            albums.append(url)
    return albums


def parse_atlas_images(html: str) -> list[str]:
    """提取相册页中的大图地址（!lrg），并转换为绝对地址。"""
    urls: list[str] = []
    for raw in re.findall(r'data-src="([^"]+)"', html):
        raw = raw.replace("&amp;", "&").strip()
        if "/static/albums/" not in raw:
            continue
        base, _, suffix = raw.partition("!")
        if suffix == "sml":
            raw = base + "!lrg"  # 缩略图统一换成大图
        elif suffix != "lrg":
            continue
        if not raw.startswith("https://"):
            raw = GIRLATLAS_BASE + raw
        filename = urlparse(raw).path.rsplit("/", 1)[-1].split("!", 1)[0]
        ext = filename.rsplit(".", 1)[-1].lower() if "." in filename else ""
        if ext not in IMAGE_EXTS:
            continue
        if raw not in urls:
            urls.append(raw)
    return urls


async def pick_girlatlas_url(client: httpx.AsyncClient) -> str:
    """随机选一个 Girl Atlas 相册，返回其中一张大图的地址。"""
    listing = await _get(
        client, GIRLATLAS_LIST_URL, headers=GIRLATLAS_PAGE_HEADERS, timeout=PAGE_TIMEOUT
    )
    albums = parse_atlas_albums(listing.text)
    if not albums:
        raise RuntimeError("列表页没有解析到相册")
    random.shuffle(albums)
    for album in albums[:MAX_ATLAS_ALBUMS]:
        page = await _get(
            client, album, headers=GIRLATLAS_PAGE_HEADERS, timeout=PAGE_TIMEOUT
        )
        images = parse_atlas_images(page.text)
        if not images:
            continue
        return random.choice(images)
    raise RuntimeError("相册页没有解析到图片")


# ---------------- Danryoku ----------------
def parse_danryoku_max_page(html: str) -> int:
    pages = [int(x) for x in re.findall(r"/page/(\d+)/", html)]
    return max([1, *pages])


def parse_danryoku_posts(html: str) -> list[str]:
    """从分类列表页的文章标题中提取文章链接。"""
    links: list[str] = []
    for href in re.findall(
        r'<h2[^>]*class="[^"]*gb-headline[^"]*"[^>]*>\s*<a[^>]+href="([^"]+)"',
        html,
    ):
        href = href.replace("&amp;", "&").strip()
        if not href.startswith(DANRYOKU_BASE + "/"):
            continue
        if any(part in href for part in ("/category/", "/tag/", "/page/")):
            continue
        if href not in links:
            links.append(href)
    return links


def parse_danryoku_images(html: str) -> list[str]:
    """提取文章正文（id="post-content"）中的图片地址（优先懒加载地址）。"""
    start = html.find('id="post-content"')
    if start == -1:
        start = html.find('class="gb-container gb-container-9d453962 entry-content')
    if start == -1:
        return []
    end = -1
    for marker in ('id="tag"', 'id="related-post"', "</article>"):
        idx = html.find(marker, start)
        if idx != -1:
            end = idx
            break
    segment = html[start:end] if end != -1 else html[start:]

    urls: list[str] = []
    for tag in re.findall(r"<img[^>]*>", segment, re.I):
        match = re.search(r'data-lazy-src="([^"]+)"', tag) or re.search(
            r'data-src="([^"]+)"', tag
        )
        if not match:
            match = re.search(r'src="(https://[^"]+)"', tag)
        if not match:
            continue
        url = match.group(1).replace("&amp;", "&").strip()
        if url.startswith("//"):
            url = "https:" + url
        if not url.startswith("https://"):
            continue
        path = urlparse(url).path.lower()
        ext = path.rsplit(".", 1)[-1] if "." in path else ""
        if ext not in IMAGE_EXTS:
            continue
        if url not in urls:
            urls.append(url)
    return urls


async def pick_danryoku_url(client: httpx.AsyncClient) -> str:
    """在 cosplay / japan / china / korea / taiwan 分类中随机取一张图片。"""
    path = random.choice(DANRYOKU_CATEGORY_PATHS)
    first = await _get(
        client, DANRYOKU_BASE + path, headers=DANRYOKU_PAGE_HEADERS, timeout=PAGE_TIMEOUT
    )
    max_page = parse_danryoku_max_page(first.text)
    reason = "没有找到可用的图片"

    for _ in range(MAX_PAGE_TRIES):
        page = random.randint(1, max_page)
        if page == 1:
            listing = first.text
        else:
            resp = await _get(
                client,
                f"{DANRYOKU_BASE}{path}page/{page}/",
                headers=DANRYOKU_PAGE_HEADERS,
                timeout=PAGE_TIMEOUT,
            )
            listing = resp.text

        links = parse_danryoku_posts(listing)
        random.shuffle(links)
        for link in links[:MAX_DANRYOKU_POSTS]:
            post = await _get(
                client, link, headers=DANRYOKU_PAGE_HEADERS, timeout=PAGE_TIMEOUT
            )
            images = parse_danryoku_images(post.text)
            if images:
                return random.choice(images)
            reason = "文章没有解析到正文图片"

    raise RuntimeError(f"没有找到可用的图片（{reason}）")


# ---------------- MissKON ----------------
def _misskon_host_ok(host: str, path: str) -> bool:
    host = (host or "").lower()
    path = (path or "").lower()
    if host == "misskon.com" or host.endswith(".misskon.com") or host == "mrcong.com" or host.endswith(".mrcong.com"):
        return "/uploads/" in path or "/images/" in path or "/media/" in path
    return host.endswith(".bp.blogspot.com")


def parse_misskon_images(html: str) -> list[str]:
    """提取文章正文（content.rendered）中的图片地址。"""
    urls: list[str] = []
    for tag in re.findall(r"<img[^>]*>", html, re.I):
        match = (
            re.search(r'data-lazy-src="([^"]+)"', tag)
            or re.search(r'data-src="([^"]+)"', tag)
            or re.search(r'src="(https://[^"]+)"', tag)
        )
        if not match:
            continue
        url = match.group(1).replace("&amp;", "&").strip()
        if not url.startswith("https://"):
            continue
        parsed = urlparse(url)
        if not _misskon_host_ok(parsed.hostname or "", parsed.path):
            continue
        ext = (parsed.path.rsplit(".", 1)[-1] if "." in parsed.path else "").lower()
        if ext not in IMAGE_EXTS:
            continue
        if url not in urls:
            urls.append(url)
    return urls


async def pick_misskon_url(client: httpx.AsyncClient) -> str:
    """MissKON：WP REST 随机页 → 随机文章 → 正文随机一张图。"""
    base = {
        "per_page": str(MISSKON_PER_PAGE),
        "page": "1",
        "_fields": "id,link,content",
    }
    first = await _get(
        client,
        f"{MISSKON_POSTS_URL}?{urlencode(base)}",
        headers=MISSKON_PAGE_HEADERS,
        timeout=PAGE_TIMEOUT,
    )
    try:
        total_pages = max(1, int(first.headers.get("x-wp-totalpages") or 1))
    except ValueError:
        total_pages = 1
    page = random.randint(1, total_pages)
    if page == 1:
        resp = first
    else:
        resp = await _get(
            client,
            f"{MISSKON_POSTS_URL}?{urlencode({**base, 'page': str(page)})}",
            headers=MISSKON_PAGE_HEADERS,
            timeout=PAGE_TIMEOUT,
        )
    try:
        posts = resp.json()
    except ValueError:
        raise RuntimeError("misskon 返回非 JSON") from None
    if not isinstance(posts, list) or not posts:
        raise RuntimeError("misskon 列表为空")
    with_images = [
        p for p in posts if isinstance(p, dict) and parse_misskon_images((p.get("content") or {}).get("rendered") or "")
    ]
    if not with_images:
        raise RuntimeError("misskon 帖子没有解析到正文图片")
    chosen = random.choice(with_images)
    return random.choice(parse_misskon_images((chosen.get("content") or {}).get("rendered") or ""))


# ---------------- CoserLab ----------------
def _coserlab_host_ok(host: str) -> bool:
    host = (host or "").lower()
    return (
        host == "nian.nz"
        or host.endswith(".nian.nz")
        or host == "coserlab.io"
        or host.endswith(".coserlab.io")
    )


def parse_coserlab_images(html: str) -> list[str]:
    """提取文章正文（content.rendered）中的 CoserLab 图库图片地址。"""
    urls: list[str] = []
    for tag in re.findall(r"<img[^>]*>", html, re.I):
        match = (
            re.search(r'data-lazy-src="([^"]+)"', tag)
            or re.search(r'data-src="([^"]+)"', tag)
            or re.search(r'src="(https://[^"]+)"', tag)
        )
        if not match:
            continue
        url = match.group(1).replace("&amp;", "&").strip()
        if url.startswith("//"):
            url = "https:" + url
        if not url.startswith("https://"):
            continue
        parsed = urlparse(url)
        if not _coserlab_host_ok(parsed.hostname or ""):
            continue
        if "/wp-content/" not in parsed.path.lower():
            continue
        ext = (parsed.path.rsplit(".", 1)[-1] if "." in parsed.path else "").lower()
        if ext not in IMAGE_EXTS:
            continue
        if url not in urls:
            urls.append(url)
    return urls


async def pick_coserlab_url(client: httpx.AsyncClient) -> str:
    """CoserLab：WP REST 随机页 → 随机文章 → 正文随机一张图。"""
    base = {
        "per_page": str(COSERLAB_PER_PAGE),
        "page": "1",
        "_fields": "id,link,content",
    }
    first = await _get(
        client,
        f"{COSERLAB_POSTS_URL}?{urlencode(base)}",
        headers=COSERLAB_PAGE_HEADERS,
        timeout=PAGE_TIMEOUT,
    )
    try:
        total_pages = max(1, int(first.headers.get("x-wp-totalpages") or 1))
    except ValueError:
        total_pages = 1
    page = random.randint(1, total_pages)
    if page == 1:
        resp = first
    else:
        resp = await _get(
            client,
            f"{COSERLAB_POSTS_URL}?{urlencode({**base, 'page': str(page)})}",
            headers=COSERLAB_PAGE_HEADERS,
            timeout=PAGE_TIMEOUT,
        )
    try:
        posts = resp.json()
    except ValueError:
        raise RuntimeError("coserlab 返回非 JSON") from None
    if not isinstance(posts, list) or not posts:
        raise RuntimeError("coserlab 列表为空")
    with_images = [
        p for p in posts if isinstance(p, dict) and parse_coserlab_images((p.get("content") or {}).get("rendered") or "")
    ]
    if not with_images:
        raise RuntimeError("coserlab 帖子没有解析到正文图片")
    chosen = random.choice(with_images)
    return random.choice(parse_coserlab_images((chosen.get("content") or {}).get("rendered") or ""))


# ---------------- GalleryEpic ----------------
def parse_galleryepic_ids(html: str) -> list[str]:
    ids: list[str] = []
    for cid in re.findall(r"/zh/cosplay/(\d+)", html):
        if cid not in ids:
            ids.append(cid)
    return ids


def parse_galleryepic_max_page(html: str) -> int:
    pages = [int(x) for x in re.findall(r"/zh/cosplays/(\d+)", html)]
    return max([1, *pages])


def parse_galleryepic_images(html: str) -> list[str]:
    """解析图集页内嵌 JSON 的 images UUID 数组；失败时回退 <img> 标签。"""
    best: list[str] = []
    for raw in re.findall(r'images\\":\[(.*?)\]', html):
        uuids = re.findall(
            r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", raw
        )
        if len(uuids) > len(best):
            best = uuids
    urls = [f"{GALLERYEPIC_STATIC}/image/{u}" for u in best]
    if not urls:
        for u in re.findall(
            r'<img[^>]+src="(https://static\.galleryepic\.xyz/image/[0-9a-f-]{36})"', html
        ):
            if u not in urls:
                urls.append(u)
    return urls


async def pick_galleryepic_url(client: httpx.AsyncClient) -> str:
    """GalleryEpic：图集列表随机页 → 随机图集 → 内嵌 images 随机一张。"""
    first = await _get(
        client,
        GALLERYEPIC_BASE + "/zh/cosplays/1",
        headers=GALLERYEPIC_PAGE_HEADERS,
        timeout=PAGE_TIMEOUT,
    )
    max_page = parse_galleryepic_max_page(first.text)
    page = random.randint(1, max_page)
    if page == 1:
        html = first.text
    else:
        resp = await _get(
            client,
            f"{GALLERYEPIC_BASE}/zh/cosplays/{page}",
            headers=GALLERYEPIC_PAGE_HEADERS,
            timeout=PAGE_TIMEOUT,
        )
        html = resp.text
    ids = parse_galleryepic_ids(html) or parse_galleryepic_ids(first.text)
    if not ids:
        raise RuntimeError("galleryepic 列表解析失败")
    random.shuffle(ids)
    reason = "图集页没有解析到图片"
    for cid in ids[:3]:
        try:
            post = await _get(
                client,
                f"{GALLERYEPIC_BASE}/zh/cosplay/{cid}",
                headers=GALLERYEPIC_PAGE_HEADERS,
                timeout=PAGE_TIMEOUT,
            )
        except RuntimeError as e:
            reason = str(e)
            continue
        imgs = parse_galleryepic_images(post.text)
        if imgs:
            return random.choice(imgs)
        reason = "图集页没有解析到图片"
    raise RuntimeError(f"galleryepic 没有可用图片（{reason}）")


# ---------------- 获取与下载 ----------------
async def fetch_image_url() -> str:
    """按权重随机选来源，返回一张图片地址；失败时用另一个来源兜底。"""
    global _last
    errors: list[str] = []
    async with _lock:
        for source in source_order():
            wait = _last + MIN_INTERVAL - time.monotonic()
            if wait > 0:
                await asyncio.sleep(wait)
            _last = time.monotonic()
            try:
                async with httpx.AsyncClient(
                    timeout=PAGE_TIMEOUT,
                    headers=BROWSER_HEADERS,
                    follow_redirects=True,
                ) as client:
                    if source == "girlatlas":
                        return await pick_girlatlas_url(client)
                    if source == "misskon":
                        return await pick_misskon_url(client)
                    if source == "coserlab":
                        return await pick_coserlab_url(client)
                    if source == "galleryepic":
                        return await pick_galleryepic_url(client)
                    return await pick_danryoku_url(client)
            except Exception as e:  # noqa: BLE001
                logger.warning(f"Saoji: 来源 {source} 获取失败: {e}")
                errors.append(f"{source}: {e}")
    raise RuntimeError("；".join(errors) or "所有来源均失败")


def _image_headers(url: str) -> dict[str, str]:
    host = urlparse(url).hostname or ""
    if host.endswith("danryoku.com"):
        return DANRYOKU_IMAGE_HEADERS
    if host.endswith(("misskon.com", "mrcong.com", "blogspot.com")):
        return MISSKON_IMAGE_HEADERS
    if host.endswith(("nian.nz", "coserlab.io")):
        return COSERLAB_IMAGE_HEADERS
    if host.endswith(("galleryepic.com", "galleryepic.xyz")):
        return GALLERYEPIC_IMAGE_HEADERS
    return GIRLATLAS_IMAGE_HEADERS


try:  # Pillow 可选：缺失时保持原样
    from PIL import Image as _PILImage
except Exception:  # noqa: BLE001
    _PILImage = None


def to_jpeg(data: bytes, filename: str) -> tuple[str, bytes]:
    """JPEG 原样返回；GIF 不转换；其余格式解码后转 JPEG（透明铺白）。"""
    if data[:3] == b"\xff\xd8\xff" or data[:6] in (b"GIF87a", b"GIF89a"):
        return filename, data
    if _PILImage is None:
        return filename, data
    try:
        import io

        with _PILImage.open(io.BytesIO(data)) as im:
            if im.mode in ("RGBA", "LA", "P"):
                rgba = im.convert("RGBA")
                bg = _PILImage.new("RGB", rgba.size, (255, 255, 255))
                bg.paste(rgba, mask=rgba.split()[-1])
                out_im = bg
            else:
                out_im = im.convert("RGB")
            out = io.BytesIO()
            out_im.save(out, format="JPEG", quality=85)
        stem = filename.rsplit(".", 1)[0] if "." in filename else filename
        return stem + ".jpg", out.getvalue()
    except Exception:  # noqa: BLE001
        return filename, data


async def download_image(url: str) -> tuple[str, bytes]:
    async with httpx.AsyncClient(timeout=IMAGE_TIMEOUT, follow_redirects=True) as client:
        resp = await _get(
            client, url, headers=_image_headers(url), timeout=IMAGE_TIMEOUT
        )
    data = resp.content
    if len(data) < 128:
        raise RuntimeError("图片下载失败（内容为空）")
    path = urlparse(url).path
    name = path.rsplit("/", 1)[-1].split("!", 1)[0]
    ext = name.rsplit(".", 1)[-1].lower() if "." in name else ""
    if ext not in IMAGE_EXTS:
        ext = "jpg"
    if not re.fullmatch(r"[\w.\-]+", name or "") or "." not in name:
        basename = f"saoji_{int(time.time())}.{ext}"
    else:
        basename = name
    return to_jpeg(data, basename)


saoji_cmd = on_command("saoji", priority=5, block=True)


@saoji_cmd.handle()
async def handle_saoji(
    bot: Bot,
    event: MessageEvent,
    args: Message = CommandArg(),
):
    try:
        count = parse_count(args.extract_plain_text())
    except ValueError as e:
        await saoji_cmd.finish(str(e))

    sent = 0
    failures: list[str] = []
    thread_id = getattr(event, "message_thread_id", None)
    chat_id = event.chat.id
    for i in range(count):
        if i:
            await asyncio.sleep(SEND_INTERVAL)
        try:
            image_url = await fetch_image_url()
            filename, data = await download_image(image_url)
        except Exception as e:  # noqa: BLE001
            logger.error(f"Saoji: 获取失败: {e}")
            failures.append(str(e))
            continue
        try:
            await bot.send_photo(
                chat_id=chat_id,
                photo=(filename, data),
                has_spoiler=True,
                message_thread_id=thread_id,
            )
            sent += 1
        except ActionFailed:
            try:
                await bot.send_document(
                    chat_id=chat_id,
                    document=(filename, data),
                    message_thread_id=thread_id,
                )
                sent += 1
            except Exception as e:  # noqa: BLE001
                logger.error(f"Saoji: 发送失败: {e}")
                failures.append(str(e))
        except Exception as e:  # noqa: BLE001
            logger.error(f"Saoji: 发送失败: {e}")
            failures.append(str(e))

    if sent == 0:
        await saoji_cmd.finish(f"获取失败：{failures[0] if failures else '未知错误'}")
    if failures:
        await saoji_cmd.finish(f"已发送 {sent} 张，{len(failures)} 张失败：{failures[0]}")
