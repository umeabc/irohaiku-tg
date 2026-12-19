"""随机 JK 图片插件（双来源各 50%）

用法：
  /jk    随机发送一张 JK 图片

来源（每次随机 50% / 50%）：
  1. cosz.com/jk（JK 分类，WP category id = 4）
  2. jk.rs（WordPress 全站，排除 Anime 分类 id=2）
  3. yituyu.com（/tag/424/ JK 标签）

  通过 WP REST API 读取总页数 -> 随机页 -> 随机帖子 -> 正文随机图片。
  首选来源失败时自动用另一个来源兜底。图片只在内存中处理，不落盘。
"""
from __future__ import annotations

import asyncio
import json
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

# ---- cosz.com ----
COSZ_BASE = "https://cosz.com"
COSZ_JK_CAT = 4  # JK 分类 id
# ---- jk.rs ----
JKRS_BASE = "https://www.jk.rs"
JKRS_EXCLUDE_CAT = 2  # Anime 分类 id，排除

PER_PAGE = 20
ATTEMPTS = 3
MIN_INTERVAL = 1.0
SOURCE_WEIGHTS: tuple[tuple[str, float], ...] = (
    ("cosz", 1 / 3),
    ("jkrs", 1 / 3),
    ("yituyu", 1 / 3),
)
# ---- yituyu ----
YITUYU_BASE = "https://www.yituyu.com"
YITUYU_TAG = 424
USER_AGENT = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
BROWSER_UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)
YITUYU_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": YITUYU_BASE + "/",
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
YITUYU_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": YITUYU_BASE + "/gallery/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
COSZ_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": COSZ_BASE + "/",
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
JKRS_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": JKRS_BASE + "/",
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
IMAGE_EXTS = {"jpg", "jpeg", "png", "webp", "gif"}
PAGE_TIMEOUT = httpx.Timeout(25.0, connect=5.0)
IMAGE_TIMEOUT = httpx.Timeout(60.0, connect=8.0)

_lock = asyncio.Lock()
_last = 0.0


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


async def _get(
    client: httpx.AsyncClient,
    url: str,
    *,
    headers: dict[str, str],
    timeout: httpx.Timeout,
    params: dict[str, str] | None = None,
) -> httpx.Response:
    last: Exception | None = None
    for attempt in range(ATTEMPTS):
        try:
            resp = await client.get(url, headers=headers, params=params, timeout=timeout)
            if resp.status_code == 200:
                return resp
            last = RuntimeError(f"HTTP {resp.status_code}")
        except httpx.HTTPError as e:
            last = e
        if attempt + 1 < ATTEMPTS:
            await asyncio.sleep(0.5)
    raise RuntimeError(f"请求失败：{last}")


def parse_images(post: dict) -> list[str]:
    content = str((post.get("content") or {}).get("rendered") or "")
    imgs: list[str] = []
    for src in re.findall(r'<img[^>]+src="([^"]+)"', content):
        src = src.replace("&amp;", "&")
        if src.startswith("//"):
            src = "https:" + src
        if not src.startswith(("http://", "https://")):
            continue
        path = urlparse(src).path.lower()
        ext = path.rsplit(".", 1)[-1] if "." in path else ""
        if ext not in IMAGE_EXTS:
            continue
        if "/thumb/" in src or "/themes/" in src or "/plugins/" in src:
            continue
        if src not in imgs:
            imgs.append(src)
    return imgs


async def _fetch_wp_random(client: httpx.AsyncClient, base: str, headers: dict[str, str], params: dict[str, str]) -> str:
    """通用 WP REST 抓取：随机页 -> 随机帖子 -> 正文随机图。"""
    fields = "id,link,title,content"
    base_params = {**params, "per_page": str(PER_PAGE), "page": "1", "_fields": fields}
    first = await _get(
        client,
        f"{base}/wp-json/wp/v2/posts",
        headers=headers,
        timeout=PAGE_TIMEOUT,
        params=base_params,
    )
    try:
        total_pages = max(int(first.headers.get("x-wp-totalpages") or 1), 1)
    except ValueError:
        total_pages = 1
    page = random.randint(1, total_pages)
    if page == 1:
        resp = first
    else:
        resp = await _get(
            client,
            f"{base}/wp-json/wp/v2/posts",
            headers=headers,
            timeout=PAGE_TIMEOUT,
            params={**base_params, "page": str(page)},
        )
    try:
        posts = resp.json()
    except json.JSONDecodeError as e:
        raise RuntimeError("WP REST 返回非 JSON") from e
    if not isinstance(posts, list) or not posts:
        raise RuntimeError("分类列表为空")
    posts = [p for p in posts if isinstance(p, dict) and parse_images(p)]
    if not posts:
        raise RuntimeError("帖子没有解析到正文图片")
    return random.choice(parse_images(random.choice(posts)))


async def _fetch_cosz(client: httpx.AsyncClient) -> str:
    return await _fetch_wp_random(
        client, COSZ_BASE, COSZ_HEADERS, {"categories": str(COSZ_JK_CAT)}
    )


async def _fetch_jkrs(client: httpx.AsyncClient) -> str:
    return await _fetch_wp_random(
        client,
        JKRS_BASE,
        JKRS_HEADERS,
        {"categories_exclude": str(JKRS_EXCLUDE_CAT)},
    )


async def _throttled(fn, client: httpx.AsyncClient) -> str:
    global _last
    async with _lock:
        wait = _last + MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _last = time.monotonic()
        return await fn(client)


async def fetch_cosz_url(client: httpx.AsyncClient) -> str:
    return await _throttled(_fetch_cosz, client)


async def fetch_jkrs_url(client: httpx.AsyncClient) -> str:
    return await _throttled(_fetch_jkrs, client)


def _yituyu_tag_url(page: int) -> str:
    if page <= 1:
        return f"{YITUYU_BASE}/tag/{YITUYU_TAG}/"
    return f"{YITUYU_BASE}/tag/{YITUYU_TAG}/p{page}/"


def parse_yituyu_galleries(html: str) -> list[str]:
    ids: list[str] = []
    for gid in re.findall(r'href="(?:https?://(?:www\.)?yituyu\.com)?/gallery/(\d+)/"', html):
        if gid not in ids:
            ids.append(gid)
    return ids


def parse_yituyu_images(html: str) -> list[str]:
    start = html.find('class="gallerypic"')
    if start == -1:
        return []
    segment = html[start:]
    end = segment.find("</div>")
    if end != -1:
        segment = segment[:end]
    urls: list[str] = []
    for raw in re.findall(r'(?:data-img|data-src|src)="([^"]+)"', segment, re.I):
        raw = raw.replace("&amp;", "&").strip()
        if raw.startswith("//"):
            raw = "https:" + raw
        if not raw.startswith(("http://", "https://")):
            continue
        parsed = urlparse(raw)
        host = (parsed.hostname or "").lower()
        if not (host == "yituyu.com" or host.endswith(".yituyu.com")):
            continue
        if not parsed.path.startswith("/pic/"):
            continue
        ext = (parsed.path.rsplit(".", 1)[-1] if "." in parsed.path else "").lower()
        if ext not in IMAGE_EXTS:
            continue
        if raw not in urls:
            urls.append(raw)
    return urls


async def _yituyu_page_exists(client: httpx.AsyncClient, page: int) -> bool:
    try:
        resp = await client.get(
            _yituyu_tag_url(page), headers=YITUYU_PAGE_HEADERS, timeout=httpx.Timeout(10.0)
        )
    except httpx.HTTPError:
        return False
    return resp.status_code == 200 and bool(parse_yituyu_galleries(resp.text))


async def _yituyu_max_page(client: httpx.AsyncClient) -> int:
    lo, hi = 1, 2
    while hi <= 512 and await _yituyu_page_exists(client, hi):
        lo, hi = hi, hi * 2
    while lo + 1 < hi:
        mid = (lo + hi) // 2
        if await _yituyu_page_exists(client, mid):
            lo = mid
        else:
            hi = mid
    return lo


async def _fetch_yituyu(client: httpx.AsyncClient) -> str:
    """yituyu：/tag/424/ 随机页 → 随机相册 → 相册初始图库随机一张。"""
    max_page = await _yituyu_max_page(client)
    page = random.randint(1, max_page)
    resp = await _get(
        client, _yituyu_tag_url(page), headers=YITUYU_PAGE_HEADERS, timeout=PAGE_TIMEOUT
    )
    galleries = parse_yituyu_galleries(resp.text)
    if not galleries:
        raise RuntimeError("yituyu 列表解析失败")
    random.shuffle(galleries)
    reason = "相册页没有解析到图片"
    for gid in galleries[:3]:
        try:
            gallery = await _get(
                client,
                f"{YITUYU_BASE}/gallery/{gid}/",
                headers=YITUYU_PAGE_HEADERS,
                timeout=PAGE_TIMEOUT,
            )
        except RuntimeError as e:
            reason = str(e)
            continue
        imgs = parse_yituyu_images(gallery.text)
        if imgs:
            return random.choice(imgs)
        reason = "相册页没有解析到图片"
    raise RuntimeError(f"yituyu 没有可用图片（{reason}）")


async def fetch_yituyu_url(client: httpx.AsyncClient) -> str:
    return await _throttled(_fetch_yituyu, client)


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
    host = urlparse(url).hostname or ""
    if host.endswith("cosz.com"):
        headers = COSZ_HEADERS
    elif host.endswith("jk.rs"):
        headers = JKRS_HEADERS
    elif host.endswith("yituyu.com"):
        headers = YITUYU_IMAGE_HEADERS
    else:
        # jk.rs 的图床（pic1.imgdb.cn 等）无需 Referer，用浏览器 UA 即可
        headers = {"User-Agent": BROWSER_UA, "Referer": JKRS_BASE + "/"}
    async with httpx.AsyncClient(timeout=IMAGE_TIMEOUT, follow_redirects=True) as client:
        resp = await _get(client, url, headers=headers, timeout=IMAGE_TIMEOUT)
    data = resp.content
    if len(data) < 128:
        raise RuntimeError("图片下载失败（内容为空）")
    ext = url.split("?", 1)[0].rsplit(".", 1)[-1].lower()
    if ext not in IMAGE_EXTS:
        ext = "jpg"
    basename = urlparse(url).path.rsplit("/", 1)[-1]
    if not re.fullmatch(r"[\w.\-]+", basename or "") or "." not in basename:
        basename = f"jk_{int(time.time())}.{ext}"
    return to_jpeg(data, basename)


jk_cmd = on_command("jk", priority=5, block=True)


@jk_cmd.handle()
async def handle_jk(bot: Bot, event: MessageEvent):
    errors: list[str] = []
    image_url: str | None = None
    try:
        async with httpx.AsyncClient(
            timeout=httpx.Timeout(30.0, connect=10.0),
            headers={"User-Agent": BROWSER_UA},
            follow_redirects=True,
        ) as client:
            for source in source_order():
                try:
                    if source == "cosz":
                        image_url = await fetch_cosz_url(client)
                    elif source == "yituyu":
                        image_url = await fetch_yituyu_url(client)
                    else:
                        image_url = await fetch_jkrs_url(client)
                    logger.info(f"JK: 使用来源 {source} 获取图片")
                    break
                except Exception as e:  # noqa: BLE001
                    logger.warning(f"JK: 来源 {source} 获取失败: {e}")
                    errors.append(f"{source}: {e}")
        if image_url is None:
            raise RuntimeError("；".join(errors) or "所有来源均失败")
        filename, data = await download_image(image_url)
    except Exception as e:  # noqa: BLE001
        logger.error(f"JK: 获取失败: {e}")
        await jk_cmd.finish(f"获取失败：{e}")

    thread_id = getattr(event, "message_thread_id", None)
    chat_id = event.chat.id
    try:
        await bot.send_photo(
            chat_id=chat_id,
            photo=(filename, data),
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
            logger.error(f"JK: 发送失败: {e}")
            await jk_cmd.finish(f"发送失败：{e}")
    except Exception as e:  # noqa: BLE001
        logger.error(f"JK: 发送失败: {e}")
        await jk_cmd.finish(f"发送失败：{e}")
