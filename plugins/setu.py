"""Lolicon API v2 随机图插件

用法：
  /setu                        默认：r18=0（非 R18）、aiType=1（非 AI）
  /setu <数量> [r18] [标签...]  可选的前置数量（1~9），如 /setu 5 r18
  /setu r18                    带 r18 参数即启用 R18（等价于 r18=1）
  /setu <标签...>              自定义标签（最多 3 个条件，AND；单个条件可用 | 表示 OR）
  /setu r18=1                  r18 也可显式设为 0/1/2（或 false/true）
  /setu aiType=2               aiType 可设 0/1/2（0 未知，1 非 AI，2 AI）
  /setu r18 <标签...>          可自由组合，如 /setu r18 ブルーアーカイブ

输出为一条带说明的图片消息：
  - PID 链接到 https://www.pixiv.net/artworks/<pid>
  - 作者 UID 链接到 https://www.pixiv.net/users/<uid>
  - 所有 tag 以 #tag 形式、空格分隔

实现要点：
  - Lolicon API 的请求参数中没有 aiType（aiType 只是响应字段），
    因此默认发送 excludeAI=true，并在本地严格筛选 aiType==1，未命中自动重试。
  - 优先使用 regular 规格图片（原图可能超过 Telegram 限制），发送失败自动降级为文档发送。
  - 图片仅保存在内存，不落盘。
"""
from __future__ import annotations

import asyncio
import html
import json
from typing import Any
from urllib.parse import urlparse

import httpx
from nonebot import on_command
from nonebot.adapters.telegram import Bot, Message
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.adapters.telegram.exception import ActionFailed
from nonebot.log import logger
from nonebot.params import CommandArg

API_URL = "https://api.lolicon.app/setu/v2"
USER_AGENT = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
CAPTION_LIMIT = 1024
NUM_PER_REQUEST = 20
MAX_ATTEMPTS = 4
DEFAULT_R18 = 0
DEFAULT_AI_TYPE = 1
IMAGE_EXTS = {"jpg", "jpeg", "png", "webp", "gif"}
MAX_COUNT = 9
SEND_INTERVAL = 1.0


def parse_count(text: str) -> tuple[int, str]:
    """解析可选的前置数量参数：/setu 5 r18 -> (5, "r18")。"""
    tokens = text.split()
    if tokens and tokens[0].startswith("@"):
        tokens = tokens[1:]
    if not tokens:
        return 1, ""
    if tokens[0].isdigit():
        count = int(tokens[0])
        if count < 1 or count > MAX_COUNT:
            raise ValueError(f"数量需要在 1 到 {MAX_COUNT} 之间")
        return count, " ".join(tokens[1:])
    return 1, text


def parse_args(text: str) -> tuple[int, int, list[str]]:
    """解析命令参数，返回 (r18, aiType, 标签条件列表)。

    支持单独的参数 r18（启用 R18，等价于 r18=1）、r18=0/1/2（或 false/true）、
    aiType=0/1/2，其余词视为标签。
    """
    tokens = text.split()
    # 群组里命令可能带 @botname 后缀，参数开头也可能残留 @botname
    if tokens and tokens[0].startswith("@"):
        tokens = tokens[1:]

    r18 = DEFAULT_R18
    ai_type = DEFAULT_AI_TYPE
    tags: list[str] = []
    for token in tokens:
        key, sep, value = token.partition("=")
        key_l = key.lower()
        if key_l == "r18" and not sep:
            # 单独的 r18 参数：启用 R18（默认仍为非 R18）
            r18 = 1
        elif sep and key_l == "r18":
            value_l = value.lower()
            if value_l in ("false", "no"):
                r18 = 0
            elif value_l in ("true", "yes"):
                r18 = 1
            else:
                try:
                    r18 = int(value)
                except ValueError:
                    raise ValueError("r18 只能是 0、1、2 或 false/true") from None
            if r18 not in (0, 1, 2):
                raise ValueError("r18 只能是 0、1、2 或 false/true")
        elif sep and key_l in ("aitype", "ai_type"):
            try:
                ai_type = int(value)
            except ValueError:
                raise ValueError("aiType 只能是 0、1、2") from None
            if ai_type not in (0, 1, 2):
                raise ValueError("aiType 只能是 0、1、2")
        else:
            tags.append(token)

    if len(tags) > 3:
        raise ValueError("标签最多 3 个条件（AND），单个条件内可用 | 表示 OR")
    return r18, ai_type, tags


async def fetch_post(r18: int, ai_type: int, tags: list[str]) -> dict[str, Any]:
    """调用 Lolicon API，返回第一个满足 r18 / aiType 条件的作品。"""
    payload: dict[str, Any] = {
        "r18": r18,
        "num": NUM_PER_REQUEST,
        "size": ["regular", "small", "original"],
    }
    if ai_type in (0, 1):
        payload["excludeAI"] = True
    if tags:
        payload["tag"] = tags

    headers = {"User-Agent": USER_AGENT, "Accept": "application/json"}
    timeout = httpx.Timeout(30.0, connect=15.0)
    async with httpx.AsyncClient(timeout=timeout, headers=headers) as client:
        for attempt in range(MAX_ATTEMPTS):
            try:
                resp = await client.post(API_URL, json=payload)
            except httpx.HTTPError as e:
                logger.warning(f"Setu: API 请求失败: {e}")
                raise RuntimeError("请求 Lolicon API 超时或网络错误") from None
            if resp.status_code == 429:
                raise RuntimeError("Lolicon API 请求过于频繁，请稍后再试")
            if resp.status_code != 200:
                raise RuntimeError(f"Lolicon API 返回 HTTP {resp.status_code}")
            try:
                body = resp.json()
            except json.JSONDecodeError:
                raise RuntimeError("Lolicon API 返回内容无法解析") from None
            if body.get("error"):
                raise RuntimeError(f"Lolicon API 错误：{body['error']}")

            for item in body.get("data") or []:
                if item.get("aiType") != ai_type:
                    continue
                if r18 == 0 and item.get("r18"):
                    continue
                if r18 == 1 and not item.get("r18"):
                    continue
                return item

            if attempt + 1 < MAX_ATTEMPTS:
                await asyncio.sleep(0.8)

    raise RuntimeError("没有找到符合条件的作品，请稍后再试或换一批标签")


def _mirror_candidates(url: str) -> list[str]:
    """直连 i.pximg.net（带 pixiv Referer）最快；镜像 i.pixiv.nl/re/cat 作为兜底。"""
    parsed = urlparse(url)
    host = (parsed.hostname or "").lower()
    candidates: list[str] = []
    if host.endswith(("pixiv.re", "pixiv.nl", "pixiv.cat", "pximg.net")):
        for h in ("i.pximg.net", "i.pixiv.nl", "i.pixiv.re", "i.pixiv.cat"):
            alt = parsed._replace(netloc=h).geturl()
            if alt != url and alt not in candidates:
                candidates.append(alt)
    candidates.append(url)
    return candidates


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


async def download_image(post: dict[str, Any]) -> tuple[str, bytes]:
    """下载到内存，不落盘。优先 regular，其次 small / original。"""
    urls = post.get("urls") or {}
    headers = {"User-Agent": USER_AGENT, "Referer": "https://www.pixiv.net/"}
    timeout = httpx.Timeout(45.0, connect=15.0)
    last_error = "没有可用的图片地址"
    async with httpx.AsyncClient(
        timeout=timeout, headers=headers, follow_redirects=True
    ) as client:
        for size in ("regular", "small", "original"):
            url = urls.get(size)
            if not url:
                continue
            for candidate in _mirror_candidates(url):
                try:
                    resp = await client.get(candidate)
                except httpx.HTTPError as e:
                    last_error = f"图片下载失败：{type(e).__name__}"
                    continue
                if resp.status_code != 200:
                    last_error = f"图片下载失败（HTTP {resp.status_code}）"
                    continue
                data = resp.content
                if len(data) < 128:
                    last_error = "图片下载失败（内容为空）"
                    continue
                ext = candidate.split("?", 1)[0].rsplit(".", 1)[-1].lower()
                if ext not in IMAGE_EXTS:
                    ext = "jpg"
                return to_jpeg(data, f"setu_{post.get('pid')}.{ext}")
    raise RuntimeError(last_error)


def _esc(value: Any) -> str:
    return html.escape(str(value), quote=False)


def build_caption(post: dict[str, Any]) -> str:
    """生成 HTML 说明文字：PID 链接、作者 UID 链接、#tag 列表。

    超长时按整个 tag 截断并加省略号，保证不超过 Telegram 的 1024 字符限制。
    """
    pid = _esc(post.get("pid"))
    uid = _esc(post.get("uid"))
    head = (
        f'PID: <a href="https://www.pixiv.net/artworks/{pid}">{pid}</a>\n'
        f'作者 UID: <a href="https://www.pixiv.net/users/{uid}">{uid}</a>'
    )
    tags = [
        f"#{_esc(tag.strip())}"
        for tag in (post.get("tags") or [])
        if str(tag).strip()
    ]
    if not tags:
        return head

    prefix = head + "\n"
    line = ""
    truncated = False
    for tag in tags:
        candidate = f"{line} {tag}" if line else tag
        if len(prefix) + len(candidate) <= CAPTION_LIMIT:
            line = candidate
        else:
            truncated = True
            break

    if truncated:
        ellipsis = " …"
        while line and len(prefix) + len(line) + len(ellipsis) > CAPTION_LIMIT:
            idx = line.rfind(" ")
            line = line[:idx] if idx != -1 else ""
        if line:
            line += ellipsis
    if not line:
        return prefix.rstrip("\n")
    return prefix + line


async def send_image(
    bot: Bot,
    event: MessageEvent,
    filename: str,
    data: bytes,
    caption: str,
    spoiler: bool = False,
) -> None:
    thread_id = getattr(event, "message_thread_id", None)
    chat_id = event.chat.id
    try:
        await bot.send_photo(
            chat_id=chat_id,
            photo=(filename, data),
            caption=caption,
            parse_mode="HTML",
            has_spoiler=spoiler,
            message_thread_id=thread_id,
        )
    except ActionFailed:
        # 图片格式/尺寸不被接受时降级为文档发送（仍是一条消息）
        await bot.send_document(
            chat_id=chat_id,
            document=(filename, data),
            caption=caption,
            parse_mode="HTML",
            message_thread_id=thread_id,
        )


setu_cmd = on_command("setu", priority=5, block=True)


@setu_cmd.handle()
async def handle_setu(
    bot: Bot,
    event: MessageEvent,
    args: Message = CommandArg(),
):
    try:
        count, rest = parse_count(args.extract_plain_text())
        r18, ai_type, tags = parse_args(rest)
    except ValueError as e:
        await setu_cmd.finish(str(e))

    sent = 0
    failures: list[str] = []
    for i in range(count):
        if i:
            await asyncio.sleep(SEND_INTERVAL)
        try:
            post = await fetch_post(r18, ai_type, tags)
            filename, data = await download_image(post)
            caption = build_caption(post)
        except Exception as e:  # noqa: BLE001
            logger.error(f"Setu: 获取失败 r18={r18} aiType={ai_type} tags={tags}: {e}")
            failures.append(str(e))
            continue
        try:
            await send_image(bot, event, filename, data, caption, bool(post.get("r18")))
            sent += 1
        except Exception as e:  # noqa: BLE001
            logger.error(f"Setu: 发送失败 pid={post.get('pid')}: {e}")
            failures.append(str(e))

    if sent == 0:
        await setu_cmd.finish(f"获取失败：{failures[0] if failures else '未知错误'}")
    if failures:
        await setu_cmd.finish(f"已发送 {sent} 张，{len(failures)} 张失败：{failures[0]}")
