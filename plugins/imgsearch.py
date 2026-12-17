"""多平台以图搜图插件（/imgsearch）

平台（参考 koishi-plugin-image-search）：
  - SauceNAO：官方 API（JSON），相似度百分比
  - IQDB：iqdb.org 上传搜索（HTML），相似度百分比
  - ascii2d：ascii2d.net 上传搜索（HTML，色合检索 + 特征检索），无相似度数值
  - AnimeTrace：api.animetrace.com（JSON），无相似度数值，按 not_confident 过滤低置信结果

规则：
  - 所有平台并行查询；每个平台只取相似度最高的一条结果
  - SauceNAO / IQDB：相似度 < 60% 时不显示
  - AnimeTrace：not_confident=True 的结果不显示（视为低置信）
  - ascii2d：不提供数值相似度，显示其最相似的一条结果（如可访问）
  - 图片仅从 Telegram 下载到内存，不落盘

用法：
  - 发图时把说明文字写成 /imgsearch
  - 或回复一张图片发送 /imgsearch
  - 或先发 /imgsearch，再在 120 秒内发送图片
  - 别名：/搜图
"""
from __future__ import annotations

import asyncio
import json
import re
import time

import httpx
from nonebot import get_plugin_config, on_command, on_message
from nonebot.adapters.telegram import Bot, Message
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.log import logger
from pydantic import BaseModel

SAUCENAO_URL = "https://saucenao.com/search.php"
SAUCENAO_MIN_INTERVAL = 7.5  # 免费 key 约 4 次/30 秒，保守节流


class ImgsearchConfig(BaseModel):
    saucenao_api_key: str = ""


plugin_config = get_plugin_config(ImgsearchConfig)
SAUCENAO_API_KEY = plugin_config.saucenao_api_key

IQDB_URL = "https://iqdb.org/"

ASCII2D_BASE = "https://ascii2d.net"

ANIMETRACE_MODELS_URL = "https://api.animetrace.com/v1/model/list"
ANIMETRACE_SEARCH_URL = "https://api.animetrace.com/v1/search"
ANIMETRACE_FALLBACK_MODEL = "animetrace-yuri-4.2"
_animetrace_model_cache: tuple[float, str] | None = None

USER_AGENT = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
BROWSER_UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

SIMILARITY_THRESHOLD = 60.0  # 低于 60% 不显示
MAX_FILE_BYTES = 10 * 1024 * 1024
PENDING_TTL = 120.0
IMAGE_SEGMENT_TYPES = {"photo", "document", "animation", "sticker"}

_pending: dict[tuple[int, str], float] = {}
_saucenao_lock = asyncio.Lock()
_saucenao_last = 0.0


# ---------------- 图片提取与下载 ----------------
def _pending_key(event: MessageEvent) -> tuple[int, str]:
    return (event.chat.id, event.get_user_id())


def _extract_from_segments(message: Message | None) -> str | None:
    if message is None:
        return None
    for seg in message:
        if seg.type in IMAGE_SEGMENT_TYPES:
            data = seg.data if isinstance(seg.data, dict) else {}
            file_id = data.get("file")
            if isinstance(file_id, str) and file_id:
                return file_id
    return None


def extract_image_file_id(event: MessageEvent) -> str | None:
    """从消息本身或回复的消息中提取图片 file_id。"""
    file_id = _extract_from_segments(event.get_message())
    if file_id:
        return file_id
    reply = getattr(event, "reply_to_message", None)
    if reply is not None:
        photo = getattr(reply, "photo", None) or []
        if photo:
            fid = getattr(photo[-1], "file_id", None)
            if fid:
                return fid
        for attr in ("document", "animation", "sticker"):
            obj = getattr(reply, attr, None)
            fid = getattr(obj, "file_id", None)
            if fid:
                return fid
    return None


def guess_mime(filename: str, data: bytes) -> str:
    if data[:3] == b"\xff\xd8\xff":
        return "image/jpeg"
    if data[:8] == b"\x89PNG\r\n\x1a\n":
        return "image/png"
    if data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "image/webp"
    if data[:6] in (b"GIF87a", b"GIF89a"):
        return "image/gif"
    ext = filename.lower().rsplit(".", 1)[-1] if "." in filename else ""
    return {
        "jpg": "image/jpeg",
        "jpeg": "image/jpeg",
        "png": "image/png",
        "webp": "image/webp",
        "gif": "image/gif",
    }.get(ext, "application/octet-stream")


async def download_telegram_file(bot: Bot, file_id: str) -> tuple[str, bytes]:
    """通过 Bot API getFile 下载图片到内存，返回 (filename, bytes)。"""
    file = await bot.get_file(file_id=file_id)
    file_path = getattr(file, "file_path", None)
    if not file_path:
        raise RuntimeError("无法获取图片文件路径")
    token = bot.bot_config.token
    url = f"https://api.telegram.org/file/bot{token}/{file_path}"
    async with httpx.AsyncClient(
        timeout=httpx.Timeout(60.0, connect=10.0), follow_redirects=True
    ) as client:
        resp = await client.get(url)
    if resp.status_code != 200:
        raise RuntimeError(f"下载 Telegram 图片失败（HTTP {resp.status_code}）")
    data = resp.content
    if not data:
        raise RuntimeError("下载到的图片为空")
    if len(data) > MAX_FILE_BYTES:
        raise RuntimeError(
            f"图片过大（{len(data) / 1024 / 1024:.1f} MB > 10 MB），无法上传搜索"
        )
    filename = file_path.rsplit("/", 1)[-1] or "image.jpg"
    return filename, data


# ---------------- SauceNAO ----------------
def normalize_source(url: str) -> str:
    """把 pixiv 旧版作品链接规范化为 artworks 链接。"""
    m = re.search(
        r"pixiv\.net/(?:member_illust\.php\?[^#]*\billust_id=|(?:en/)?artworks/|i/)(\d+)",
        url,
    )
    if m:
        return f"https://www.pixiv.net/artworks/{m.group(1)}"
    return url


def pick_source_link(result: dict) -> str | None:
    data = result.get("data") or {}
    urls = [
        u.strip()
        for u in (data.get("ext_urls") or [])
        if isinstance(u, str) and u.strip()
    ]
    if urls:
        return normalize_source(urls[0])
    source = data.get("source")
    if isinstance(source, str):
        source = source.strip()
        if source.startswith(("http://", "https://")):
            return normalize_source(source)
    pixiv_id = data.get("pixiv_id")
    if pixiv_id is not None and str(pixiv_id).isdigit():
        return f"https://www.pixiv.net/artworks/{pixiv_id}"
    return None


def pick_best(results: list[dict]) -> tuple[float, dict]:
    """遍历所有结果，取相似度最高的一条。"""
    best_sim = -1.0
    best: dict | None = None
    for r in results:
        if not isinstance(r, dict):
            continue
        try:
            sim = float((r.get("header") or {}).get("similarity") or 0)
        except (TypeError, ValueError):
            sim = 0.0
        if sim > best_sim:
            best_sim = sim
            best = r
    if best is None:
        raise RuntimeError("没有找到搜索结果")
    return best_sim, best


def _friendly_saucenao_error(message: str, status: object) -> str:
    low = message.lower()
    if "anonymous account" in low or "invalid api key" in low or "api key" in low:
        return "SauceNAO API Key 无效或未启用"
    if "limit" in low or "exceeded" in low or "too many" in low:
        return "SauceNAO 请求过于频繁或额度已用尽"
    if "image" in low and ("need" in low or "url" in low or "usable" in low):
        return "SauceNAO 无法处理这张图片"
    return f"SauceNAO 返回错误（status={status}）"


async def search_saucenao(filename: str, data: bytes, mime: str) -> str | None:
    if not SAUCENAO_API_KEY:
        raise RuntimeError("未配置 SAUCENAO_API_KEY")
    global _saucenao_last
    async with _saucenao_lock:
        wait = _saucenao_last + SAUCENAO_MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _saucenao_last = time.monotonic()
        try:
            async with httpx.AsyncClient(
                timeout=httpx.Timeout(60.0, connect=10.0),
                headers={"User-Agent": USER_AGENT},
            ) as client:
                resp = await client.post(
                    SAUCENAO_URL,
                    data={
                        "output_type": "2",
                        "db": "999",
                        "numres": "10",
                        "api_key": SAUCENAO_API_KEY,
                    },
                    files={"file": (filename, data, mime)},
                )
        except httpx.HTTPError as e:
            raise RuntimeError(f"请求失败：{type(e).__name__}") from None

    try:
        payload = resp.json()
    except (ValueError, json.JSONDecodeError):
        raise RuntimeError(f"返回异常（HTTP {resp.status_code}）") from None

    header = payload.get("header") or {}
    if header.get("status") != 0:
        message = str(header.get("message") or f"HTTP {resp.status_code}")
        raise RuntimeError(_friendly_saucenao_error(message, header.get("status")))

    results = payload.get("results") or []
    if not results:
        return None
    best_sim, best = pick_best(results)
    if best_sim < SIMILARITY_THRESHOLD:
        return None
    link = pick_source_link(best)
    if not link:
        return f"SauceNAO（{best_sim:.2f}%）\n该结果没有可用的来源链接"
    return f"SauceNAO（{best_sim:.2f}%）\n{link}"


# ---------------- IQDB ----------------
def parse_iqdb(html: str) -> list[tuple[float, str]]:
    """解析 IQDB 结果页，返回 [(similarity, source_url), ...]。"""
    results: list[tuple[float, str]] = []
    for block in html.split("<div><table>")[1:]:
        block = block.split("</table>")[0]
        m = re.search(r'<a href="([^"]+)"', block)
        s = re.search(r"(\d+(?:\.\d+)?)%\s*similarity", block)
        if m and s:
            url = m.group(1)
            if url.startswith("//"):
                url = "https:" + url
            results.append((float(s.group(1)), url))
    return results


async def search_iqdb(filename: str, data: bytes, mime: str) -> str | None:
    try:
        async with httpx.AsyncClient(
            timeout=httpx.Timeout(60.0, connect=10.0),
            headers={"User-Agent": BROWSER_UA},
            follow_redirects=True,
        ) as client:
            resp = await client.post(
                IQDB_URL, files={"file": (filename, data, mime)}
            )
    except httpx.HTTPError as e:
        raise RuntimeError(f"请求失败：{type(e).__name__}") from None
    if resp.status_code != 200:
        raise RuntimeError(f"HTTP {resp.status_code}")
    results = parse_iqdb(resp.text)
    if not results:
        return None
    sim, url = max(results, key=lambda x: x[0])
    if sim < SIMILARITY_THRESHOLD:
        return None
    return f"IQDB（{sim:g}%）\n{url}"


# ---------------- ascii2d ----------------
def parse_ascii2d(html: str) -> str | None:
    """解析 ascii2d 结果页，返回第一条结果的来源链接。"""
    parts = html.split('class="item-box')
    # parts[1] 是查询图片本身，结果从 parts[2] 开始
    for part in parts[2:]:
        detail = part.split("detail-box", 1)
        if len(detail) < 2:
            continue
        m = re.search(r'<a[^>]+href="([^"]+)"', detail[1])
        if not m:
            continue
        url = m.group(1)
        if url.startswith("//"):
            url = "https:" + url
        elif url.startswith("/"):
            url = ASCII2D_BASE + url
        if url.startswith(("http://", "https://")):
            return url
    return None


async def search_ascii2d(filename: str, data: bytes, mime: str) -> str | None:
    headers = {"User-Agent": "PostmanRuntime/7.29.0"}
    try:
        async with httpx.AsyncClient(
            timeout=httpx.Timeout(60.0, connect=10.0),
            headers=headers,
            follow_redirects=True,
        ) as client:
            resp = await client.post(
                f"{ASCII2D_BASE}/search/file",
                files={"file": (filename, data, mime)},
            )
            if resp.status_code != 200:
                if resp.status_code == 403 and (
                    resp.headers.get("cf-mitigated") == "challenge"
                    or "Just a moment" in resp.text[:2000]
                ):
                    raise RuntimeError("Cloudflare 拦截（403）")
                raise RuntimeError(f"HTTP {resp.status_code}")
            html = resp.text
            url = parse_ascii2d(html)
            # 特征检索（bovw）
            h = re.search(r'class="hash"[^>]*>\s*([^<\s]+)\s*<', html)
            if h:
                try:
                    r2 = await client.get(
                        f"{ASCII2D_BASE}/search/bovw/{h.group(1)}"
                    )
                    if r2.status_code == 200:
                        url2 = parse_ascii2d(r2.text)
                        if url2:
                            url = url2
                except httpx.HTTPError:
                    pass
    except httpx.HTTPError as e:
        raise RuntimeError(f"请求失败：{type(e).__name__}") from None
    if not url:
        return None
    return f"ascii2d（不提供相似度数值，最相似结果）\n{url}"


# ---------------- AnimeTrace ----------------
async def _animetrace_model(client: httpx.AsyncClient) -> str:
    global _animetrace_model_cache
    now = time.monotonic()
    if _animetrace_model_cache and _animetrace_model_cache[0] > now:
        return _animetrace_model_cache[1]
    try:
        resp = await client.get(ANIMETRACE_MODELS_URL)
        models = (resp.json() or {}).get("data") or []
        enabled = [m for m in models if isinstance(m, dict) and m.get("enabled")]
        chosen = next((m for m in enabled if m.get("default")), None)
        if chosen is None and enabled:
            chosen = enabled[0]
        if chosen and chosen.get("id"):
            model = str(chosen["id"])
            _animetrace_model_cache = (now + 3600, model)
            return model
    except (httpx.HTTPError, ValueError, json.JSONDecodeError):
        pass
    return ANIMETRACE_FALLBACK_MODEL


def pick_animetrace(payload: dict) -> tuple[str, str] | None:
    """返回第一个高置信度人物框的 (角色, 作品)；全部低置信则返回 None。"""
    for block in payload.get("data") or []:
        if not isinstance(block, dict):
            continue
        if block.get("not_confident"):
            continue  # 低置信，不显示
        chars = block.get("character") or []
        if chars and isinstance(chars[0], dict):
            return str(chars[0].get("character") or ""), str(chars[0].get("work") or "")
    return None


async def search_animetrace(filename: str, data: bytes, mime: str) -> str | None:
    async with httpx.AsyncClient(
        timeout=httpx.Timeout(60.0, connect=10.0),
        headers={"User-Agent": BROWSER_UA},
    ) as client:
        model = await _animetrace_model(client)
        try:
            resp = await client.post(
                ANIMETRACE_SEARCH_URL,
                files={"file": (filename, data, mime)},
                data={"model": model, "is_multi": "1", "ai_detect": "0"},
            )
        except httpx.HTTPError as e:
            raise RuntimeError(f"请求失败：{type(e).__name__}") from None
    try:
        payload = resp.json()
    except (ValueError, json.JSONDecodeError):
        raise RuntimeError(f"返回异常（HTTP {resp.status_code}）") from None
    if payload.get("code") != 0:
        msg = payload.get("zh_message") or payload.get("message") or f"code={payload.get('code')}"
        raise RuntimeError(str(msg))
    picked = pick_animetrace(payload)
    if picked is None:
        return None  # 无高置信结果
    character, work = picked
    return f"AnimeTrace（不提供相似度数值，高置信结果）\n角色：{character} / 作品：{work}"


# ---------------- 聚合与命令 ----------------
async def _safe(name: str, fn, filename: str, data: bytes, mime: str):
    try:
        block = await fn(filename, data, mime)
        if block:
            logger.info(f"ImgSearch: {name} 有结果")
        return block
    except Exception as e:  # noqa: BLE001
        logger.warning(f"ImgSearch: {name} 失败: {e}")
        raise RuntimeError(str(e)) from None


async def search_all(filename: str, data: bytes) -> str:
    mime = guess_mime(filename, data)
    engines = [
        ("SauceNAO", search_saucenao),
        ("IQDB", search_iqdb),
        ("ascii2d", search_ascii2d),
        ("AnimeTrace", search_animetrace),
    ]
    outcomes = await asyncio.gather(
        *(_safe(name, fn, filename, data, mime) for name, fn in engines),
        return_exceptions=True,
    )
    blocks: list[str] = []
    failed: list[str] = []
    for (name, _), outcome in zip(engines, outcomes):
        if isinstance(outcome, BaseException):
            failed.append(f"{name}（{outcome}）")
        elif outcome:
            blocks.append(outcome)

    text = "\n\n".join(blocks)
    if failed:
        note = "未获取到结果：" + "；".join(failed)
        text = f"{text}\n\n{note}" if text else f"没有找到相似度 ≥60% 的结果\n{note}"
    if not text:
        text = "没有找到相似度 ≥60% 的结果"
    return text


imgsearch_cmd = on_command("imgsearch", aliases={"搜图"}, priority=5, block=True)


@imgsearch_cmd.handle()
async def handle_imgsearch(bot: Bot, event: MessageEvent):
    key = _pending_key(event)
    file_id = extract_image_file_id(event)
    if file_id is None:
        now = time.monotonic()
        for k in [k for k, v in _pending.items() if v < now]:
            _pending.pop(k, None)
        _pending[key] = now + PENDING_TTL
        await imgsearch_cmd.finish(
            "请发送要搜索的图片：\n"
            "· 直接把 /imgsearch 作为图片的说明文字发送\n"
            "· 或回复一张图片发送 /imgsearch\n"
            f"· 现在已经发送 /imgsearch 的话，{int(PENDING_TTL)} 秒内直接发图片即可"
        )
    _pending.pop(key, None)
    try:
        filename, data = await download_telegram_file(bot, file_id)
        text = await search_all(filename, data)
    except Exception as e:  # noqa: BLE001
        logger.error(f"ImgSearch: 搜索失败: {e}")
        await imgsearch_cmd.finish(f"搜图失败：{e}")
    await imgsearch_cmd.finish(text)


_imgsearch_watch = on_message(priority=10, block=False)


@_imgsearch_watch.handle()
async def handle_pending_image(bot: Bot, event: MessageEvent):
    key = _pending_key(event)
    expire_at = _pending.get(key)
    if expire_at is None:
        return
    if expire_at < time.monotonic():
        _pending.pop(key, None)
        return
    if event.get_plaintext().strip().startswith(("/", "／")):
        return
    file_id = extract_image_file_id(event)
    if file_id is None:
        return
    _pending.pop(key, None)
    try:
        filename, data = await download_telegram_file(bot, file_id)
        text = await search_all(filename, data)
    except Exception as e:  # noqa: BLE001
        logger.error(f"ImgSearch: 搜索失败: {e}")
        await _imgsearch_watch.finish(f"搜图失败：{e}")
    await _imgsearch_watch.finish(text)
