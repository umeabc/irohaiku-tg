"""随机 COSPLAY 图片插件（多来源加权）

用法：
  /cos    随机获取一张 cosplay 图片并发送

来源与权重（每次随机）：
  - JKAPI 半次元 cosplay 接口（25%）：https://jkapi.com/api/bcy_cos
  - pandadiu.com（25%）：COS 聚合分类 30，列表页随机页 -> 随机帖子 -> 正文 .con 内随机图
  - cosz.com（25%）：WordPress REST API 取 Cosplay 分类（3）随机页 -> 随机帖子 -> 正文随机图
  - a2cy.com（25%）：/acg/cos/ 分类列表随机页 -> 随机文章 -> 正文图库随机图
  - pangcy.net（1/6）：WordPress REST API 排除手办分类（124）随机页 -> 随机文章 -> 正文随机图
  - yituyu.com（1/6）：/tag/46/ 列表随机页 -> 随机相册 -> 相册初始图库随机一张

  按权重选出首选来源；失败时依次用剩余来源兜底，全部失败才报错。
  图片下载到内存后直接上传 Telegram，不落盘。
"""
from __future__ import annotations

import asyncio
import json
import random
import re
import time
from urllib.parse import urlparse

import httpx
from nonebot import get_plugin_config, on_command
from nonebot.adapters.telegram import Bot
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.adapters.telegram.exception import ActionFailed
from nonebot.log import logger
from pydantic import BaseModel

# ---- JKAPI ----
API_BASES = [
    "https://d-hk-01.aaapi.top",
    "https://jkapi.com",
]
API_PATH = "/api/bcy_cos"


class CosConfig(BaseModel):
    jkapi_key: str = ""


plugin_config = get_plugin_config(CosConfig)
API_KEY = plugin_config.jkapi_key

# ---- pandadiu ----
PANDADIU_BASE = "https://www.pandadiu.com"
PANDADIU_CAT = 30  # COS 聚合分类（正片 31 + 场照 75）

# ---- cosz ----
COSZ_BASE = "https://cosz.com"
COSZ_CAT = 3  # Cosplay 分类
COSZ_PER_PAGE = 20

# ---- a2cy ----
A2CY_BASE = "https://a2cy.com"
A2CY_CAT_PATH = "/acg/cos/"

# ---- pangcy ----
PANGCY_BASE = "https://pangcy.net"
PANGCY_POSTS_URL = PANGCY_BASE + "/wp-json/wp/v2/posts"
PANGCY_EXCLUDE_CAT = 124  # 手办
PANGCY_PER_PAGE = 20

# ---- yituyu ----
YITUYU_BASE = "https://www.yituyu.com"
YITUYU_COS_TAG = 46
YITUYU_JK_TAG = 424

# 来源权重（总和为 1），每次随机选一个首选来源
SOURCE_WEIGHTS: tuple[tuple[str, float], ...] = (
    ("jkapi", 1 / 6),
    ("pandadiu", 1 / 6),
    ("cosz", 1 / 6),
    ("a2cy", 1 / 6),
    ("pangcy", 1 / 6),
    ("yituyu", 1 / 6),
)

USER_AGENT = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
BROWSER_UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)
IMAGE_EXTS = {"jpg", "jpeg", "png", "webp", "gif"}

# 抓取站点对非浏览器 UA 不友好，且跨境线路偶发超时，因此用浏览器 UA + 重试
PDD_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": PANDADIU_BASE + "/",
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
COSZ_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": COSZ_BASE + "/",
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
A2CY_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": A2CY_BASE + A2CY_CAT_PATH,
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
A2CY_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": A2CY_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
PANGCY_PAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": PANGCY_BASE + "/",
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
}
PANGCY_IMAGE_HEADERS = {
    "User-Agent": BROWSER_UA,
    "Referer": PANGCY_BASE + "/",
    "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
}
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
API_HEADERS = {"User-Agent": USER_AGENT, "Accept": "application/json"}

ATTEMPTS = 3
PAGE_TIMEOUT = httpx.Timeout(20.0, connect=5.0)
IMAGE_TIMEOUT = httpx.Timeout(60.0, connect=8.0)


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
    timeout: httpx.Timeout | None = None,
    attempts: int = ATTEMPTS,
    params: dict[str, str] | None = None,
) -> httpx.Response:
    """带重试的 GET，返回 200 响应；否则抛 RuntimeError。"""
    last: Exception | None = None
    for attempt in range(attempts):
        try:
            resp = await client.get(
                url,
                headers=headers,
                params=params,
                timeout=timeout or PAGE_TIMEOUT,
            )
            if resp.status_code == 200:
                return resp
            last = RuntimeError(f"HTTP {resp.status_code}")
        except httpx.HTTPError as e:
            last = e
        if attempt + 1 < attempts:
            await asyncio.sleep(0.5)
    raise RuntimeError(f"请求失败：{last}")


# ---------------- JKAPI ----------------
async def fetch_image_url(client: httpx.AsyncClient) -> str:
    """依次尝试 JKAPI 各接口域名，返回图片 URL。"""
    if not API_KEY:
        raise RuntimeError("未配置 JKAPI_KEY")
    errors: list[str] = []
    for base in API_BASES:
        try:
            resp = await _get(
                client,
                base + API_PATH,
                headers=API_HEADERS,
                timeout=httpx.Timeout(25.0, connect=8.0),
                params={"type": "json", "apiKey": API_KEY},
            )
        except RuntimeError as e:
            errors.append(f"{base}: {e}")
            continue
        try:
            data = resp.json()
        except json.JSONDecodeError:
            errors.append(f"{base}: 返回非 JSON")
            continue
        if not isinstance(data, dict):
            errors.append(f"{base}: 返回格式异常")
            continue
        content = str(data.get("content") or "").strip()
        if content.startswith(("http://", "https://")):
            return content
        msg = data.get("msg") or data.get("message") or data.get("error")
        errors.append(f"{base}: {msg or '未返回图片地址'}")
    raise RuntimeError("；".join(errors) or "没有可用的接口")


# ---------------- pandadiu ----------------
_pdd_lock = asyncio.Lock()
_pdd_last = 0.0
_PDD_MIN_INTERVAL = 1.0


def _parse_posts(html: str) -> list[str]:
    return list(dict.fromkeys(re.findall(r'href="(/show-\d+-\d+-1\.html)"', html)))


def _parse_post_images(html: str) -> list[str]:
    block = re.search(
        r'<div class="con">([\s\S]*?)</div>\s*<div class="footer">', html
    )
    if not block:
        return []
    imgs: list[str] = []
    for src in re.findall(r'<img[^>]+src="([^"]+)"', block.group(1)):
        if "/uploadfile/" not in src:
            continue
        if src.startswith("http"):
            url = src
        elif src.startswith("/"):
            url = PANDADIU_BASE + src
        else:
            url = PANDADIU_BASE + "/" + src
        if url not in imgs:
            imgs.append(url)
    return imgs


async def _fetch_pandadiu(client: httpx.AsyncClient) -> str:
    """从 pandadiu COS 聚合分类随机取一张正文图片地址。"""
    list_html = (
        await _get(client, f"{PANDADIU_BASE}/list-{PANDADIU_CAT}-1.html", headers=PDD_HEADERS)
    ).text
    posts = _parse_posts(list_html)
    if not posts:
        raise RuntimeError("pandadiu 列表解析失败")
    pages = [int(x) for x in re.findall(rf"list-{PANDADIU_CAT}-(\d+)\.html", list_html)]
    max_page = max([1, *pages])
    page = random.randint(1, max_page)
    if page != 1:
        page_html = (
            await _get(
                client,
                f"{PANDADIU_BASE}/list-{PANDADIU_CAT}-{page}.html",
                headers=PDD_HEADERS,
            )
        ).text
        page_posts = _parse_posts(page_html)
        if page_posts:
            posts = page_posts

    post_path = random.choice(posts)
    post_url = PANDADIU_BASE + post_path
    post_html = (await _get(client, post_url, headers=PDD_HEADERS)).text
    imgs = _parse_post_images(post_html)
    if not imgs:
        raise RuntimeError(f"pandadiu 帖子没有可解析的图片: {post_url}")
    return random.choice(imgs)


async def fetch_pandadiu_url(client: httpx.AsyncClient) -> str:
    """限制访问频率（最短间隔 1 秒）后抓取 pandadiu 随机图地址。"""
    global _pdd_last
    async with _pdd_lock:
        wait = _pdd_last + _PDD_MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _pdd_last = time.monotonic()
        return await _fetch_pandadiu(client)


# ---------------- cosz ----------------
_cosz_lock = asyncio.Lock()
_cosz_last = 0.0
_COSZ_MIN_INTERVAL = 1.0


def _parse_cosz_images(post: dict) -> list[str]:
    content = str((post.get("content") or {}).get("rendered") or "")
    imgs: list[str] = []
    for src in re.findall(r'<img[^>]+src="([^"]+)"', content):
        src = src.replace("&amp;", "&")
        if "/wp-content/uploads/" not in src or "/thumb/" in src:
            continue
        if src.startswith("//"):
            src = "https:" + src
        if src not in imgs:
            imgs.append(src)
    return imgs


async def _fetch_cosz(client: httpx.AsyncClient) -> str:
    """通过 WP REST API 从 cosz.com Cosplay 分类随机取一张正文图片地址。"""
    fields = "id,link,title,content"
    # 两次请求必须使用相同的 per_page，X-WP-TotalPages 才是正确页数
    first = await _get(
        client,
        f"{COSZ_BASE}/wp-json/wp/v2/posts",
        headers=COSZ_HEADERS,
        timeout=httpx.Timeout(25.0, connect=5.0),
        params={
            "categories": str(COSZ_CAT),
            "per_page": str(COSZ_PER_PAGE),
            "page": "1",
            "_fields": fields,
        },
    )
    try:
        total_pages = int(first.headers.get("x-wp-totalpages") or 1)
    except ValueError:
        total_pages = 1
    total_pages = max(total_pages, 1)
    page = random.randint(1, total_pages)

    if page == 1:
        resp = first
    else:
        params = {
            "categories": str(COSZ_CAT),
            "per_page": str(COSZ_PER_PAGE),
            "page": str(page),
            "_fields": fields,
        }
        resp = await _get(
            client,
            f"{COSZ_BASE}/wp-json/wp/v2/posts",
            headers=COSZ_HEADERS,
            timeout=httpx.Timeout(25.0, connect=5.0),
            params=params,
        )
    try:
        posts = resp.json()
    except json.JSONDecodeError as e:
        raise RuntimeError("cosz 返回非 JSON") from e
    if not isinstance(posts, list) or not posts:
        raise RuntimeError("cosz 列表为空")
    posts = [p for p in posts if isinstance(p, dict) and _parse_cosz_images(p)]
    if not posts:
        raise RuntimeError("cosz 帖子没有解析到正文图片")
    post = random.choice(posts)
    imgs = _parse_cosz_images(post)
    return random.choice(imgs)


async def fetch_cosz_url(client: httpx.AsyncClient) -> str:
    """限制访问频率（最短间隔 1 秒）后抓取 cosz 随机图地址。"""
    global _cosz_last
    async with _cosz_lock:
        wait = _cosz_last + _COSZ_MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _cosz_last = time.monotonic()
        return await _fetch_cosz(client)


# ---------------- a2cy ----------------
_a2cy_lock = asyncio.Lock()
_a2cy_last = 0.0
_A2CY_MIN_INTERVAL = 1.0


def _a2cy_page_url(page: int) -> str:
    if page <= 1:
        return A2CY_BASE + A2CY_CAT_PATH
    return f"{A2CY_BASE}{A2CY_CAT_PATH}index_{page}.html"


def _parse_a2cy_posts(html: str) -> list[str]:
    """从分类列表页提取文章链接（旧版 /acg/cos/cosplay/... 与移动版 /phone/list/cos/...）。"""
    out: list[str] = []
    patterns = (
        r'href="(/acg/cos/cosplay/\d{4}-\d{2}-\d{2}/\d+\.html)"',
        r'href="(/phone/list/cos/\d+\.html)"',
    )
    for pattern in patterns:
        for path in re.findall(pattern, html):
            url = A2CY_BASE + path.replace("&amp;", "&")
            if url not in out:
                out.append(url)
    return out


def _parse_a2cy_images(html: str) -> list[str]:
    """提取文章正文图库内的 a2cy 本站图片（过滤推荐位与失效外链图床）。"""
    start = html.find('class="imgBox"')
    end_markers = ('class="check-ranking"', "<!-- 猜你喜欢 -->")
    if start == -1:
        start = html.find('class="cy_cosCon"')
        end_markers = ('class="cy_ranking"', 'class="cy_indexSidebar"')
    if start == -1:
        return []
    segment = html[start:]
    end = len(segment)
    for marker in end_markers:
        idx = segment.find(marker)
        if idx != -1 and idx < end:
            end = idx
    segment = segment[:end]

    urls: list[str] = []
    for tag in re.findall(r"<img[^>]*>", segment, re.I):
        match = (
            re.search(r'data-loadsrc="([^"]+)"', tag)
            or re.search(r'data-original="([^"]+)"', tag)
            or re.search(r'data-src="([^"]+)"', tag)
            or re.search(r'\ssrc="([^"]+)"', tag)
        )
        if not match:
            continue
        raw = match.group(1).replace("&amp;", "&").strip()
        if not raw or raw.startswith("data:"):
            continue
        if raw.startswith("//"):
            raw = "https:" + raw
        if raw.startswith("https://"):
            url = raw
        elif raw.startswith("http://"):
            url = "https://" + raw[len("http://") :]
        elif raw.startswith("/"):
            url = A2CY_BASE + raw
        else:
            url = A2CY_BASE + "/" + raw
        parsed = urlparse(url)
        host = (parsed.hostname or "").lower()
        if not (host == "a2cy.com" or host.endswith(".a2cy.com")):
            continue
        if not parsed.path.startswith("/d/file/"):
            continue
        ext = (parsed.path.rsplit(".", 1)[-1] if "." in parsed.path else "").lower()
        if ext not in IMAGE_EXTS:
            continue
        if url not in urls:
            urls.append(url)
    return urls


async def _fetch_a2cy(client: httpx.AsyncClient) -> str:
    """a2cy：分类列表随机页 → 随机文章 → 正文随机一张图。"""
    timeout = httpx.Timeout(20.0, connect=6.0)
    first = await _get(client, _a2cy_page_url(1), headers=A2CY_PAGE_HEADERS, timeout=timeout)
    html = first.text
    pages = [int(x) for x in re.findall(r"index_(\d+)\.html", html)]
    max_page = max([1, *pages])
    posts = _parse_a2cy_posts(html)
    page = random.randint(1, max_page)
    if page != 1:
        try:
            resp = await _get(
                client, _a2cy_page_url(page), headers=A2CY_PAGE_HEADERS, timeout=timeout
            )
            page_posts = _parse_a2cy_posts(resp.text)
            if page_posts:
                posts = page_posts
        except RuntimeError:
            pass
    if not posts:
        raise RuntimeError("a2cy 列表解析失败")
    random.shuffle(posts)
    reason = "文章没有解析到图片"
    for post_url in posts[:3]:
        try:
            post = await _get(client, post_url, headers=A2CY_PAGE_HEADERS, timeout=timeout)
        except RuntimeError as e:
            reason = str(e)
            continue
        imgs = _parse_a2cy_images(post.text)
        if imgs:
            return random.choice(imgs)
        reason = "文章没有解析到图片"
    raise RuntimeError(f"a2cy 没有可用图片（{reason}）")


async def fetch_a2cy_url(client: httpx.AsyncClient) -> str:
    """限制访问频率（最短间隔 1 秒）后抓取 a2cy 随机图地址。"""
    global _a2cy_last
    async with _a2cy_lock:
        wait = _a2cy_last + _A2CY_MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _a2cy_last = time.monotonic()
        return await _fetch_a2cy(client)


# ---------------- pangcy ----------------
_pangcy_lock = asyncio.Lock()
_pangcy_last = 0.0
_PANGCY_MIN_INTERVAL = 1.0


def _pangcy_host_ok(host: str, path: str) -> bool:
    host = (host or "").lower()
    path = (path or "").lower()
    if "/wp-content/uploads/" not in path:
        return False
    return (
        host == "pangcy.net"
        or host.endswith(".pangcy.net")
        or host == "imgpanpan.vip"
        or host.endswith(".imgpanpan.vip")
    )


def _parse_pangcy_images(html: str) -> list[str]:
    """提取正文图片（pangcy.net / imgpanpan.vip，接受 http 与 https）。"""
    urls: list[str] = []
    for tag in re.findall(r"<img[^>]*>", html, re.I):
        match = (
            re.search(r'(?:data-lazy-src|data-src|src)="([^"]+)"', tag)
        )
        if not match:
            continue
        raw = match.group(1).replace("&amp;", "&").strip()
        if not raw or raw.startswith("data:"):
            continue
        if raw.startswith("//"):
            raw = "https:" + raw
        if not raw.startswith(("http://", "https://")):
            continue
        parsed = urlparse(raw)
        if not _pangcy_host_ok(parsed.hostname or "", parsed.path):
            continue
        ext = (parsed.path.rsplit(".", 1)[-1] if "." in parsed.path else "").lower()
        if ext not in IMAGE_EXTS:
            continue
        if raw not in urls:
            urls.append(raw)
    return urls


async def _fetch_pangcy(client: httpx.AsyncClient) -> str:
    """pangcy：WP REST 随机页（排除手办分类）→ 随机文章 → 正文随机一张图。"""
    timeout = httpx.Timeout(20.0, connect=6.0)
    base_params = {
        "per_page": str(PANGCY_PER_PAGE),
        "page": "1",
        "categories_exclude": str(PANGCY_EXCLUDE_CAT),
        "_fields": "id,link,content,categories",
    }
    first = await _get(
        client,
        PANGCY_POSTS_URL,
        headers=PANGCY_PAGE_HEADERS,
        timeout=timeout,
        params=base_params,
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
            PANGCY_POSTS_URL,
            headers=PANGCY_PAGE_HEADERS,
            timeout=timeout,
            params={**base_params, "page": str(page)},
        )
    body = resp.text
    idx = body.find("[")
    if idx > 0:
        body = body[idx:]  # 接口响应前可能带 PHP Warning HTML
    try:
        posts = json.loads(body)
    except ValueError as e:
        raise RuntimeError("pangcy 返回非 JSON") from e
    if not isinstance(posts, list) or not posts:
        raise RuntimeError("pangcy 列表为空")
    with_images = []
    for p in posts:
        if not isinstance(p, dict):
            continue
        if PANGCY_EXCLUDE_CAT in (p.get("categories") or []):
            continue
        if _parse_pangcy_images(((p.get("content") or {}).get("rendered")) or ""):
            with_images.append(p)
    if not with_images:
        raise RuntimeError("pangcy 帖子没有解析到正文图片")
    chosen = random.choice(with_images)
    return random.choice(_parse_pangcy_images(((chosen.get("content") or {}).get("rendered")) or ""))


async def fetch_pangcy_url(client: httpx.AsyncClient) -> str:
    """限制访问频率（最短间隔 1 秒）后抓取 pangcy 随机图地址。"""
    global _pangcy_last
    async with _pangcy_lock:
        wait = _pangcy_last + _PANGCY_MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _pangcy_last = time.monotonic()
        return await _fetch_pangcy(client)


# ---------------- yituyu ----------------
_yituyu_lock = asyncio.Lock()
_yituyu_last = 0.0
_YITUYU_MIN_INTERVAL = 1.0
_YITUYU_PAGE_TTL = 6 * 3600
_yituyu_max_pages: dict[int, tuple[float, int]] = {}


def _yituyu_tag_url(tag: int, page: int) -> str:
    if page <= 1:
        return f"{YITUYU_BASE}/tag/{tag}/"
    return f"{YITUYU_BASE}/tag/{tag}/p{page}/"


def _parse_yituyu_galleries(html: str) -> list[str]:
    ids: list[str] = []
    for m in re.findall(r'href="(?:https?://(?:www\.)?yituyu\.com)?/gallery/(\d+)/"', html):
        if m not in ids:
            ids.append(m)
    return ids


def _parse_yituyu_images(html: str) -> list[str]:
    start = html.find('class="gallerypic"')
    if start == -1:
        return []
    segment = html[start:]
    end = segment.find("</div>")
    if end != -1:
        segment = segment[:end]
    urls: list[str] = []
    for m in re.findall(r'(?:data-img|data-src|src)="([^"]+)"', segment, re.I):
        raw = m.replace("&amp;", "&").strip()
        if not raw or raw.startswith("data:"):
            continue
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


async def _yituyu_page_exists(client: httpx.AsyncClient, tag: int, page: int) -> bool:
    try:
        resp = await client.get(
            _yituyu_tag_url(tag, page), headers=YITUYU_PAGE_HEADERS, timeout=httpx.Timeout(10.0)
        )
    except httpx.HTTPError:
        return False
    return resp.status_code == 200 and bool(_parse_yituyu_galleries(resp.text))


async def _yituyu_max_page(client: httpx.AsyncClient, tag: int) -> int:
    cached = _yituyu_max_pages.get(tag)
    if cached and time.monotonic() - cached[0] < _YITUYU_PAGE_TTL:
        return cached[1]
    lo, hi = 1, 2
    while hi <= 512 and await _yituyu_page_exists(client, tag, hi):
        lo, hi = hi, hi * 2
    while lo + 1 < hi:
        mid = (lo + hi) // 2
        if await _yituyu_page_exists(client, tag, mid):
            lo = mid
        else:
            hi = mid
    _yituyu_max_pages[tag] = (time.monotonic(), lo)
    return lo


async def _fetch_yituyu(client: httpx.AsyncClient, tag: int) -> str:
    """yituyu：tag 列表随机页 → 随机相册 → 相册初始图库随机一张图。"""
    timeout = httpx.Timeout(20.0, connect=6.0)
    max_page = await _yituyu_max_page(client, tag)
    page = random.randint(1, max_page)
    try:
        resp = await _get(client, _yituyu_tag_url(tag, page), headers=YITUYU_PAGE_HEADERS, timeout=timeout)
    except RuntimeError:
        resp = await _get(client, _yituyu_tag_url(tag, 1), headers=YITUYU_PAGE_HEADERS, timeout=timeout)
    galleries = _parse_yituyu_galleries(resp.text)
    if not galleries and page != 1:
        resp = await _get(client, _yituyu_tag_url(tag, 1), headers=YITUYU_PAGE_HEADERS, timeout=timeout)
        galleries = _parse_yituyu_galleries(resp.text)
    if not galleries:
        raise RuntimeError("yituyu 列表解析失败")
    random.shuffle(galleries)
    reason = "相册页没有解析到图片"
    for gid in galleries[:3]:
        try:
            gallery = await _get(
                client, f"{YITUYU_BASE}/gallery/{gid}/", headers=YITUYU_PAGE_HEADERS, timeout=timeout
            )
        except RuntimeError as e:
            reason = str(e)
            continue
        imgs = _parse_yituyu_images(gallery.text)
        if imgs:
            return random.choice(imgs)
        reason = "相册页没有解析到图片"
    raise RuntimeError(f"yituyu 没有可用图片（{reason}）")


async def fetch_yituyu_url(client: httpx.AsyncClient, tag: int = YITUYU_COS_TAG) -> str:
    """限制访问频率（最短间隔 1 秒）后抓取 yituyu 随机图地址。"""
    global _yituyu_last
    async with _yituyu_lock:
        wait = _yituyu_last + _YITUYU_MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _yituyu_last = time.monotonic()
        return await _fetch_yituyu(client, tag)


# ---------------- 下载与发送 ----------------
def _download_headers(url: str) -> dict[str, str]:
    host = urlparse(url).hostname or ""
    if host.endswith("pandadiu.com"):
        return PDD_HEADERS
    if host.endswith("cosz.com"):
        return COSZ_HEADERS
    if host.endswith("a2cy.com"):
        return A2CY_IMAGE_HEADERS
    if host.endswith("pangcy.net") or host.endswith("imgpanpan.vip"):
        return PANGCY_IMAGE_HEADERS
    if host.endswith("yituyu.com"):
        return YITUYU_IMAGE_HEADERS
    return {"User-Agent": USER_AGENT, "Referer": "https://jkapi.com/"}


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
    timeout = IMAGE_TIMEOUT
    async with httpx.AsyncClient(
        timeout=timeout, follow_redirects=True
    ) as client:
        resp = await _get(
            client,
            url,
            headers=_download_headers(url),
            timeout=timeout,
            attempts=ATTEMPTS,
        )
    data = resp.content
    if len(data) < 128:
        raise RuntimeError("图片下载失败（内容为空）")
    ext = url.split("?", 1)[0].rsplit(".", 1)[-1].lower()
    if ext not in IMAGE_EXTS:
        ext = "jpg"
    basename = urlparse(url).path.rsplit("/", 1)[-1]
    if not re.fullmatch(r"[\w.\-]+", basename or "") or "." not in basename:
        basename = f"cos_{int(time.time())}.{ext}"
    return to_jpeg(data, basename)


cos_cmd = on_command("cos", priority=5, block=True)


@cos_cmd.handle()
async def handle_cos(bot: Bot, event: MessageEvent):
    timeout = httpx.Timeout(30.0, connect=10.0)
    headers = {"User-Agent": USER_AGENT, "Referer": COSZ_BASE + "/"}
    errors: list[str] = []
    image_url: str | None = None

    try:
        async with httpx.AsyncClient(
            timeout=timeout, headers=headers, follow_redirects=True
        ) as client:
            for source in source_order():
                try:
                    if source == "pandadiu":
                        image_url = await fetch_pandadiu_url(client)
                    elif source == "cosz":
                        image_url = await fetch_cosz_url(client)
                    elif source == "a2cy":
                        image_url = await fetch_a2cy_url(client)
                    elif source == "pangcy":
                        image_url = await fetch_pangcy_url(client)
                    elif source == "yituyu":
                        image_url = await fetch_yituyu_url(client, YITUYU_COS_TAG)
                    else:
                        image_url = await fetch_image_url(client)
                    logger.info(f"Cos: 使用来源 {source} 获取图片")
                    break
                except Exception as e:  # noqa: BLE001
                    logger.warning(f"Cos: 来源 {source} 获取失败: {e}")
                    errors.append(f"{source}: {e}")
        if image_url is None:
            raise RuntimeError("；".join(errors) or "所有来源均失败")
        filename, data = await download_image(image_url)
    except Exception as e:  # noqa: BLE001
        logger.error(f"Cos: 获取失败: {e}")
        await cos_cmd.finish(f"获取失败：{e}")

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
            logger.error(f"Cos: 发送失败: {e}")
            await cos_cmd.finish(f"发送失败：{e}")
    except Exception as e:  # noqa: BLE001
        logger.error(f"Cos: 发送失败: {e}")
        await cos_cmd.finish(f"发送失败：{e}")
