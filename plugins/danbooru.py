"""Danbooru 随机图插件

用法：
  /danbooru                  默认搜索 1girl，并限定 rating:safe，发 1 张
  /danbooru <数量>           发多张，如 /danbooru 3（1~10 张，每张单独一条消息）
  /danbooru <数量> <tags...> 多张 + 自定义标签，如 /danbooru 3 cat_ears
  /danbooru <tags...>        自定义标签（空格分隔），未指定 rating: 时自动追加 rating:safe

实现要点：
  - 通过 curl 子进程请求 Danbooru（Cloudflare 会拦截非浏览器 TLS 指纹的 HTTP 客户端，
    但放行使用自报 UA 的 curl）
  - 图片下载到内存后直接上传 Telegram，不落盘、不留缓存
  - 已获取的帖子 ID 记录在 data/danbooru_seen.json，避免重复
"""
from __future__ import annotations

import asyncio
import json
import re
import time
from pathlib import Path
from typing import Any
from urllib.parse import urlencode

from nonebot import get_driver, get_plugin_config, on_command
from nonebot.adapters.telegram import Bot, Message
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.adapters.telegram.exception import ActionFailed
from nonebot.adapters.telegram.model import BotCommand
from nonebot.log import logger
from nonebot.params import CommandArg
from pydantic import BaseModel

DANBOORU_BASE = "https://danbooru.donmai.us"
USER_AGENT = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
SEEN_FILE = Path(__file__).resolve().parent.parent / "data" / "danbooru_seen.json"
MAX_SEEN = 20000  # 最多保留最近 20000 条去重记录
MAX_IMAGE_BYTES = 20 * 1024 * 1024
IMAGE_EXTS = {"jpg", "jpeg", "png", "webp", "gif"}
API_INTERVAL = 1.0  # 两次 Danbooru API 请求的最小间隔（秒）
MAX_COUNT = 10  # 单次最多发送的张数
SEND_INTERVAL = 1.0  # 多张图片之间的发送间隔（秒）

# 黑名单 tag：随机抽到带这些 tag 的图片时跳过并重抽
BLACKLIST_TAGS = {"yaoi", "scat", "guro", "furry"}


class DanbooruConfig(BaseModel):
    danbooru_login: str | None = None
    danbooru_api_key: str | None = None


plugin_config = get_plugin_config(DanbooruConfig)

# ---------------- 已获取记录（去重） ----------------
_seen_list: list[int] = []
_seen_set: set[int] = set()
_seen_loaded = False


def _load_seen() -> None:
    global _seen_loaded
    if _seen_loaded:
        return
    ids: list[int] = []
    try:
        data = json.loads(SEEN_FILE.read_text(encoding="utf-8"))
        ids = [int(x) for x in data.get("seen", [])]
    except FileNotFoundError:
        pass
    except Exception as e:  # noqa: BLE001
        logger.warning(f"Danbooru: 读取历史记录失败，将从空记录开始: {e}")
    _seen_list[:] = ids[-MAX_SEEN:]
    _seen_set.clear()
    _seen_set.update(_seen_list)
    _seen_loaded = True


def _remember(pid: int) -> None:
    _load_seen()
    if pid in _seen_set:
        return
    _seen_list.append(pid)
    _seen_set.add(pid)
    while len(_seen_list) > MAX_SEEN:
        _seen_set.discard(_seen_list.pop(0))
    try:
        SEEN_FILE.parent.mkdir(parents=True, exist_ok=True)
        tmp = SEEN_FILE.with_suffix(".json.tmp")
        tmp.write_text(json.dumps({"seen": _seen_list}), encoding="utf-8")
        tmp.replace(SEEN_FILE)
    except Exception as e:  # noqa: BLE001
        logger.warning(f"Danbooru: 保存历史记录失败: {e}")


# ---------------- curl 封装 ----------------
async def _run_curl(args: list[str], timeout: float) -> tuple[int, bytes, bytes]:
    proc = await asyncio.create_subprocess_exec(
        *args,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    try:
        out, err = await asyncio.wait_for(proc.communicate(), timeout=timeout + 5)
    except TimeoutError:
        proc.kill()
        await proc.wait()
        raise RuntimeError("请求 Danbooru 超时") from None
    return proc.returncode, out, err


def _curl_base() -> list[str]:
    return ["curl", "-sS", "-A", USER_AGENT]


async def _get_json(url: str, timeout: float = 30) -> Any:
    args = [
        *_curl_base(),
        "--max-time",
        str(int(timeout)),
        "-H",
        "Accept: application/json",
        "-w",
        "\n__HTTP__:%{http_code}",
        url,
    ]
    rc, out, err = await _run_curl(args, timeout)
    if rc != 0:
        detail = err.decode("utf-8", "replace").strip().splitlines()
        raise RuntimeError(detail[-1] if detail else f"curl 错误（退出码 {rc}）")
    text = out.decode("utf-8", "replace")
    body, _, status = text.rpartition("\n__HTTP__:")
    try:
        code = int(status.strip())
    except ValueError:
        code = 0
    if code == 404:
        raise RuntimeError("没有找到符合条件的图片（请检查标签是否有效）")
    if code == 403:
        raise RuntimeError("Danbooru 拒绝了请求（Cloudflare 403）")
    if code == 429:
        raise RuntimeError("请求过于频繁，请稍后再试")
    if code >= 500:
        raise RuntimeError("Danbooru 服务器异常或查询超时，请稍后再试")
    if code != 200:
        raise RuntimeError(f"Danbooru 返回 HTTP {code}")
    try:
        return json.loads(body)
    except json.JSONDecodeError as e:
        raise RuntimeError("Danbooru 返回内容无法解析") from e


async def _download(url: str, timeout: float = 90) -> bytes:
    args = [
        *_curl_base(),
        "-f",
        "--max-time",
        str(int(timeout)),
        "--max-filesize",
        str(MAX_IMAGE_BYTES),
        "-H",
        "Referer: https://danbooru.donmai.us/",
        url,
    ]
    rc, out, err = await _run_curl(args, timeout)
    if rc != 0:
        detail = err.decode("utf-8", "replace").strip().splitlines()
        raise RuntimeError(detail[-1] if detail else f"图片下载失败（退出码 {rc}）")
    return out


_api_lock = asyncio.Lock()
_last_api = 0.0


async def _api_get(url: str) -> Any:
    global _last_api
    wait = _last_api + API_INTERVAL - time.monotonic()
    if wait > 0:
        await asyncio.sleep(wait)
    _last_api = time.monotonic()
    return await _get_json(url)


def _random_url(tags: list[str]) -> str:
    # 注意：/posts/random.json 不接受超过 2 个搜索 tag（HTTP 422），所以黑名单在本地过滤
    params = {"tags": " ".join(tags)}
    if plugin_config.danbooru_login and plugin_config.danbooru_api_key:
        params["login"] = plugin_config.danbooru_login
        params["api_key"] = plugin_config.danbooru_api_key
    return f"{DANBOORU_BASE}/posts/random.json?{urlencode(params)}"


async def pick_post(tags: list[str], attempts: int = 8) -> dict[str, Any]:
    """随机取一张未获取过的静态图片帖子，并立即记为已获取。"""
    url = _random_url(tags)
    async with _api_lock:
        _load_seen()
        for _ in range(attempts):
            data = await _api_get(url)
            if not isinstance(data, dict) or "id" not in data:
                raise RuntimeError("没有找到符合条件的图片")
            ext = str(data.get("file_ext") or "").lower()
            image_url = data.get("large_file_url") or data.get("file_url")
            if ext not in IMAGE_EXTS or not image_url:
                continue  # 视频/动图等非静态图片，换一张
            if BLACKLIST_TAGS & set(str(data.get("tag_string") or "").split()):
                continue  # 命中黑名单 tag，换一张
            pid = int(data["id"])
            if pid in _seen_set:
                continue
            _remember(pid)
            return data
    raise RuntimeError("连续抽到的图片都已获取过或不是静态图片，请稍后再试或换一批标签")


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
    url = post.get("large_file_url") or post.get("file_url")
    if not url:
        raise RuntimeError("该帖子没有可用的图片地址")
    ext = str(post.get("file_ext") or "jpg").lower()
    try:
        data = await _download(url)
    except RuntimeError:
        file_url = post.get("file_url")
        if file_url and file_url != url:
            data = await _download(file_url)
        else:
            raise
    if len(data) < 128:
        raise RuntimeError("图片下载失败（内容为空）")
    return to_jpeg(data, f"danbooru_{post['id']}.{ext}")


def normalize_source(source: str) -> str:
    """把 Pixiv 原图直链替换为作品页链接。

    例如：
      https://i.pximg.net/img-original/img/2025/11/09/21/46/18/137287454_p0.jpg
      -> https://www.pixiv.net/artworks/137287454
    旧版 https://www.pixiv.net/member_illust.php?mode=medium&illust_id=123
      -> https://www.pixiv.net/artworks/123
    其它来源链接原样返回。
    """
    text = source.strip()
    if not text:
        return text
    low = text.lower()
    path = text.split("?", 1)[0].split("#", 1)[0]
    if any(host in low for host in ("pximg.net", "pixiv.re")):
        m = re.search(
            r"/(\d+)_p\d+(?:_[A-Za-z0-9]+)?\.(?:jpe?g|png|gif|webp)$", path, re.I
        )
        if m:
            return f"https://www.pixiv.net/artworks/{m.group(1)}"
    m = re.search(
        r"pixiv\.net/(?:member_illust\.php\?[^#]*\billust_id=|(?:en/)?artworks/|i/)(\d+)",
        text,
    )
    if m:
        return f"https://www.pixiv.net/artworks/{m.group(1)}"
    return text


def build_caption(post: dict[str, Any]) -> str:
    pid = post.get("id")
    artists = " ".join(str(post.get("tag_string_artist") or "").split())
    source = normalize_source(str(post.get("source") or "").strip())
    file_url = str(post.get("file_url") or "").strip()
    lines = [
        f"图片地址：{DANBOORU_BASE}/posts/{pid}",
        f"画师：{artists.replace(' ', ', ') if artists else '未知'}",
        f"原图地址（Source）：{source or '无'}",
    ]
    if file_url:
        lines.append(f"原图直链：{file_url}")
    return "\n".join(lines)


# ---------------- 命令处理 ----------------
def parse_args(text: str) -> tuple[int, list[str]]:
    """解析命令参数，返回 (数量, 标签列表)。

    首个参数若是纯数字则作为数量（1~MAX_COUNT），其余作为标签。
    """
    tokens = text.split()
    # 群组里命令可能带 @botname 后缀，参数开头也可能残留 @botname
    if tokens and tokens[0].startswith("@"):
        tokens = tokens[1:]
    count = 1
    if tokens and tokens[0].isdigit():
        count = int(tokens[0])
        tokens = tokens[1:]
    if count < 1 or count > MAX_COUNT:
        raise ValueError(f"数量需要在 1 到 {MAX_COUNT} 之间")
    tags = tokens if tokens else ["1girl"]
    if not any("rating:" in t for t in tags):
        tags = [*tags, "rating:safe"]
    return count, tags


async def send_image(
    bot: Bot,
    event: MessageEvent,
    post: dict[str, Any],
    filename: str,
    data: bytes,
) -> None:
    caption = build_caption(post)
    short_caption = caption if len(caption) <= 1024 else None
    thread_id = getattr(event, "message_thread_id", None)
    chat_id = event.chat.id
    # Questionable / Explicit 图片在 Telegram 中加 spoiler 遮罩
    rating = str(post.get("rating") or "").strip().lower()
    has_spoiler = rating in {"q", "e", "questionable", "explicit"}

    try:
        await bot.send_photo(
            chat_id=chat_id,
            photo=(filename, data),
            caption=short_caption,
            has_spoiler=has_spoiler,
            message_thread_id=thread_id,
        )
    except ActionFailed:
        # 图片格式/尺寸不被接受时降级为文档发送
        await bot.send_document(
            chat_id=chat_id,
            document=(filename, data),
            caption=short_caption,
            message_thread_id=thread_id,
        )

    if short_caption is None:
        await bot.send(event, caption[:4096])


danbooru_cmd = on_command("danbooru", priority=5, block=True)


@danbooru_cmd.handle()
async def handle_danbooru(
    bot: Bot,
    event: MessageEvent,
    args: Message = CommandArg(),
):
    try:
        count, tags = parse_args(args.extract_plain_text())
    except ValueError as e:
        await danbooru_cmd.finish(str(e))

    sent = 0
    failures: list[str] = []
    for i in range(count):
        if i:
            await asyncio.sleep(SEND_INTERVAL)
        try:
            post = await pick_post(tags)
            filename, data = await download_image(post)
            await send_image(bot, event, post, filename, data)
            sent += 1
        except Exception as e:  # noqa: BLE001
            logger.error(f"Danbooru: 第 {i + 1}/{count} 张失败 tags={tags}: {e}")
            failures.append(str(e))

    if sent == 0:
        await danbooru_cmd.finish(f"获取失败：{failures[0] if failures else '未知错误'}")
    if failures:
        await danbooru_cmd.finish(f"已发送 {sent} 张，{len(failures)} 张失败：{failures[0]}")


# ---------------- 注册 Telegram 命令菜单 ----------------
_driver = get_driver()


@_driver.on_bot_connect
async def _register_commands(bot: Bot):
    try:
        await bot.set_my_commands(
            [
                BotCommand(command="start", description="开始使用"),
                BotCommand(command="danbooru", description="随机获取一张 Danbooru 图片"),
                BotCommand(command="setu", description="随机获取一张 Pixiv 图片"),
                BotCommand(command="cos", description="随机获取一张 cosplay 图片"),
                BotCommand(command="jk", description="随机获取一张 JK 图片"),
                BotCommand(command="ip", description="查询 IP 地址信息"),
                BotCommand(command="imgsearch", description="以图搜图"),
            ]
        )
    except Exception as e:  # noqa: BLE001
        logger.warning(f"Danbooru: 设置命令菜单失败: {e}")
