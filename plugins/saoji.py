"""PixiBB / Girl Atlas / Danryoku 随机图插件（隐藏命令）

用法：
  /saoji    随机发送一张图片（图片始终带 spoiler）

来源与权重（每次随机）：
  - PixiBB：hub.pixibb.com/albums/ 随机页 → 随机作品页 → 正文随机一张图
  - Girl Atlas：www.girl-atlas.com/daily-updates 随机相册 → 页内随机一张大图
  - Danryoku：danryoku.com 的 cosplay / japan / china / korea / taiwan 分类
    随机分类 → 随机页 → 随机文章 → 正文随机一张图

实现要点：
  - PixiBB 过滤 AI / 二次元内容：
      * 分类：ai-lookbook、almost-real、anime、toon-girls
      * AI 相关标签（ai、aigirl、ai-generated 等）
    nude 作品直接返回（图片始终带 spoiler 遮罩）
  - 首选来源失败时自动用另一个来源兜底
  - 图片在内存中下载后直接上传 Telegram，不落盘
  - 仅用 on_command 注册，不写入 Telegram 命令菜单，也不在 /help 中展示
"""
from __future__ import annotations

import asyncio
import random
import re
import time
from urllib.parse import urlparse

import httpx
from nonebot import on_command
from nonebot.adapters.telegram import Bot
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.adapters.telegram.exception import ActionFailed
from nonebot.log import logger

HUB_BASE = "https://hub.pixibb.com"
ALBUMS_URL = HUB_BASE + "/albums/"
GIRLATLAS_BASE = "https://www.girl-atlas.com"
GIRLATLAS_LIST_URL = GIRLATLAS_BASE + "/daily-updates"
DANRYOKU_BASE = "https://danryoku.com"
DANRYOKU_CATEGORY_PATHS = [
    "/category/cosplay/",
    "/category/country/japan/",
    "/category/country/china/",
    "/category/country/korea/",
    "/category/country/taiwan/",
]

# 来源权重（总和为 1），PixiBB / Girl Atlas 各 25%，Danryoku 50%
SOURCE_WEIGHTS: tuple[tuple[str, float], ...] = (
    ("pixibb", 0.25),
    ("girlatlas", 0.25),
    ("danryoku", 0.50),
)

# PixiBB 默认排除的分类（AI 图 / 二次元，用户指定全部排除）
EXCLUDE_CATEGORIES = {"ai-lookbook", "almost-real", "anime", "toon-girls"}
# PixiBB AI 相关标签，始终排除
AI_TAGS = {
    "ai",
    "ai-art",
    "ai-girl",
    "aigirl",
    "ai-generated",
    "ai-enhanced",
    "midjourney",
    "stable-diffusion",
}
BROWSER_UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)
BROWSER_HEADERS = {"User-Agent": BROWSER_UA}
PIXIBB_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": HUB_BASE + "/",
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
PIXIBB_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": HUB_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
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
IMAGE_EXTS = {"jpg", "jpeg", "png", "webp", "gif"}

ATTEMPTS = 3
PAGE_TIMEOUT = httpx.Timeout(25.0, connect=6.0)
IMAGE_TIMEOUT = httpx.Timeout(60.0, connect=8.0)
MIN_INTERVAL = 1.0
MAX_PAGE_TRIES = 3  # PixiBB 最多换几个列表页
MAX_POST_TRIES = 8  # PixiBB 每页最多检查几个作品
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


# ---------------- PixiBB ----------------
def parse_max_page(html: str) -> int:
    pages = [int(x) for x in re.findall(r"/albums/page/(\d+)/", html)]
    return max([1, *pages])


def parse_post_links(html: str) -> list[str]:
    """从列表页的 post-title 标题中提取作品链接（限 cosplay / sexy 子站）。"""
    links: list[str] = []
    for href in re.findall(
        r'<h2[^>]*class="post-title[^"]*"[^>]*>\s*<a[^>]+href="([^"]+)"', html
    ):
        href = href.replace("&amp;", "&").strip()
        host = urlparse(href).hostname or ""
        if host not in ("cosplay.pixibb.com", "sexy.pixibb.com"):
            continue
        if href not in links:
            links.append(href)
    return links


def parse_article(html: str) -> tuple[set[str], set[str]] | None:
    """解析作品页 article 的分类/标签 class。"""
    match = re.search(r'<article[^>]*class="([^"]*)"', html)
    if not match:
        return None
    classes = match.group(1).split()
    categories = {c[len("category-") :] for c in classes if c.startswith("category-")}
    tags = {c[len("tag-") :] for c in classes if c.startswith("tag-")}
    return categories, tags


def check_post(categories: set[str], tags: set[str]) -> str | None:
    """检查作品是否可用；返回 None 表示通过，否则返回跳过原因。"""
    excluded = EXCLUDE_CATEGORIES & categories
    if excluded:
        return f"排除分类 {sorted(excluded)}"
    ai_tags = AI_TAGS & tags
    if ai_tags:
        return f"AI 标签 {sorted(ai_tags)}"
    return None


def parse_images(html: str) -> list[str]:
    """提取作品正文（entry-content）中的图片地址。"""
    start = html.find('class="entry-content')
    if start == -1:
        return []
    end = html.find("post-tags", start)
    if end == -1:
        end = html.find("</article>", start)
    segment = html[start:end] if end != -1 else html[start:]

    urls: list[str] = []
    for tag in re.findall(r"<img[^>]*>", segment, re.I):
        match = re.search(r'data-src="([^"]+)"', tag) or re.search(
            r'src="([^"]+)"', tag
        )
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


async def pick_pixibb_url(client: httpx.AsyncClient) -> str:
    """随机选一个符合条件的 PixiBB 作品，返回其中一张图片的地址。"""
    first = await _get(
        client, ALBUMS_URL, headers=PIXIBB_PAGE_HEADERS, timeout=PAGE_TIMEOUT
    )
    max_page = parse_max_page(first.text)
    reason = "没有符合条件的作品"

    for _ in range(MAX_PAGE_TRIES):
        page = random.randint(1, max_page)
        if page == 1:
            listing = first.text
        else:
            resp = await _get(
                client,
                f"{HUB_BASE}/albums/page/{page}/",
                headers=PIXIBB_PAGE_HEADERS,
                timeout=PAGE_TIMEOUT,
            )
            listing = resp.text

        links = parse_post_links(listing)
        random.shuffle(links)
        for link in links[:MAX_POST_TRIES]:
            post = await _get(
                client, link, headers=PIXIBB_PAGE_HEADERS, timeout=PAGE_TIMEOUT
            )
            parsed = parse_article(post.text)
            if not parsed:
                reason = "作品页缺少 article 信息"
                continue
            categories, tags = parsed
            skip = check_post(categories, tags)
            if skip:
                logger.debug(f"Saoji: 跳过 {link}：{skip}")
                reason = skip
                continue
            images = parse_images(post.text)
            if not images:
                reason = "作品没有解析到正文图片"
                continue
            return random.choice(images)

    raise RuntimeError(f"没有符合条件的图片（{reason}）")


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
                    if source == "pixibb":
                        return await pick_pixibb_url(client)
                    if source == "girlatlas":
                        return await pick_girlatlas_url(client)
                    return await pick_danryoku_url(client)
            except Exception as e:  # noqa: BLE001
                logger.warning(f"Saoji: 来源 {source} 获取失败: {e}")
                errors.append(f"{source}: {e}")
    raise RuntimeError("；".join(errors) or "所有来源均失败")


def _image_headers(url: str) -> dict[str, str]:
    host = urlparse(url).hostname or ""
    if host.endswith("girl-atlas.com"):
        return GIRLATLAS_IMAGE_HEADERS
    if host.endswith("danryoku.com"):
        return DANRYOKU_IMAGE_HEADERS
    return PIXIBB_IMAGE_HEADERS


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
    return basename, data


saoji_cmd = on_command("saoji", priority=5, block=True)


@saoji_cmd.handle()
async def handle_saoji(bot: Bot, event: MessageEvent):
    try:
        image_url = await fetch_image_url()
        filename, data = await download_image(image_url)
    except Exception as e:  # noqa: BLE001
        logger.error(f"Saoji: 获取失败: {e}")
        await saoji_cmd.finish(f"获取失败：{e}")

    thread_id = getattr(event, "message_thread_id", None)
    chat_id = event.chat.id
    try:
        await bot.send_photo(
            chat_id=chat_id,
            photo=(filename, data),
            has_spoiler=True,
            message_thread_id=thread_id,
        )
    except ActionFailed:
        try:
            await bot.send_document(
                chat_id=chat_id,
                document=(filename, data),
                message_thread_id=thread_id,
            )
        except Exception as e:  # noqa: BLE001
            logger.error(f"Saoji: 发送失败: {e}")
            await saoji_cmd.finish(f"发送失败：{e}")
    except Exception as e:  # noqa: BLE001
        logger.error(f"Saoji: 发送失败: {e}")
        await saoji_cmd.finish(f"发送失败：{e}")
