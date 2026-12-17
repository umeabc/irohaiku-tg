"""IP 信息查询插件

用法：
  /ip <ipaddr>    调用 ip-api.com 查询指定 IP 的信息

说明：
  - 使用 ip-api.com 免费接口（仅支持 HTTP）：
    http://ip-api.com/json/{ip}?lang=zh-CN&fields=...
  - 先用 Python ipaddress 校验 IP 合法性，再请求接口
  - 免费接口限制约 45 次/分钟，做一个简单节流 + 内存缓存
  - 结果以一条文本消息返回（国家/地区、城市、ISP、ASN、时区、经纬度、代理/移动/托管标记等）
  - 当请求来自 AstrBot 桥接（nonebot_plugin_astrbot_bridge）时，改为渲染成一张 PNG 图片返回
"""
from __future__ import annotations

import asyncio
import glob
import io
import ipaddress
import sys
import time
from pathlib import Path

import httpx
from nonebot import on_command
from nonebot.adapters.telegram import Bot, Message
from nonebot.adapters.telegram.event import MessageEvent
from nonebot.log import logger
from nonebot.params import CommandArg

API_URL = "http://ip-api.com/json/{ip}"
USER_AGENT = "irohaiku-telegram-bot/1.0 (Telegram bot; https://t.me/irohaiku_bot)"
FIELDS = (
    "status,message,query,country,countryCode,region,regionName,city,zip,"
    "lat,lon,timezone,isp,org,as,asname,reverse,mobile,proxy,hosting"
)
CACHE_TTL = 600.0  # 缓存 10 分钟
CACHE_MAX = 128
MIN_INTERVAL = 1.4  # 约 45 次/分钟上限

_FONT_CANDIDATES = (
    (
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc",
    ),
    (
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Medium.ttc",
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc",
    ),
    (
        "/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
        "/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
    ),
    (
        "/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
        "/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
    ),
)

_cache: dict[str, tuple[float, str]] = {}
_lock = asyncio.Lock()
_last_request = 0.0


def validate_ip(text: str) -> str:
    """校验并规范化 IP 字符串，非法时抛 ValueError。"""
    text = text.strip()
    if not text:
        raise ValueError("缺少 IP 地址")
    try:
        return str(ipaddress.ip_address(text))
    except ValueError:
        raise ValueError("无效的 IP 地址（请输入 IPv4 或 IPv6 地址）") from None


async def query_ip(ip: str) -> str:
    """查询 IP 信息并返回格式化文本。"""
    global _last_request
    now = time.monotonic()
    cached = _cache.get(ip)
    if cached and cached[0] > now:
        return cached[1]

    async with _lock:
        wait = _last_request + MIN_INTERVAL - time.monotonic()
        if wait > 0:
            await asyncio.sleep(wait)
        _last_request = time.monotonic()
        try:
            async with httpx.AsyncClient(
                timeout=httpx.Timeout(15.0, connect=8.0),
                headers={
                    "User-Agent": USER_AGENT,
                    "Accept": "application/json",
                },
            ) as client:
                resp = await client.get(
                    API_URL.format(ip=ip),
                    params={"lang": "zh-CN", "fields": FIELDS},
                )
        except httpx.HTTPError as e:
            raise RuntimeError(f"请求 ip-api.com 失败：{type(e).__name__}") from None

    if resp.status_code == 429:
        raise RuntimeError("ip-api.com 请求过于频繁，请稍后再试")
    if resp.status_code != 200:
        raise RuntimeError(f"ip-api.com 返回 HTTP {resp.status_code}")
    try:
        data = resp.json()
    except ValueError:
        raise RuntimeError("ip-api.com 返回内容无法解析") from None

    if data.get("status") != "success":
        message = str(data.get("message") or "查询失败")
        friendly = {
            "private range": "该 IP 属于私有/内网地址，无法查询",
            "reserved range": "该 IP 属于保留地址，无法查询",
            "invalid query": "无效的 IP 地址",
            "quota exceeded": "查询配额已用尽，请稍后再试",
        }.get(message, message)
        raise RuntimeError(friendly)

    text = format_result(data)
    _cache[ip] = (time.monotonic() + CACHE_TTL, text)
    if len(_cache) > CACHE_MAX:
        oldest = min(_cache, key=lambda k: _cache[k][0])
        _cache.pop(oldest, None)
    return text


def _yes(value: object) -> str:
    return "是" if value else "否"


def format_result(data: dict) -> str:
    ip = data.get("query") or ""
    country = data.get("country") or ""
    cc = data.get("countryCode") or ""
    region = data.get("regionName") or ""
    region_code = data.get("region") or ""
    city = data.get("city") or ""
    zip_code = data.get("zip") or ""
    timezone = data.get("timezone") or ""
    isp = data.get("isp") or ""
    org = data.get("org") or ""
    asn = data.get("as") or ""
    asname = data.get("asname") or ""
    reverse = data.get("reverse") or ""
    lat = data.get("lat")
    lon = data.get("lon")

    lines = [f"IP：{ip}"]
    if country:
        lines.append(f"国家/地区：{country}" + (f"（{cc}）" if cc else ""))
    if region:
        lines.append(f"省/州：{region}" + (f"（{region_code}）" if region_code else ""))
    if city:
        lines.append(f"城市：{city}")
    if zip_code:
        lines.append(f"邮编：{zip_code}")
    if timezone:
        lines.append(f"时区：{timezone}")
    if isp:
        lines.append(f"ISP：{isp}")
    if org and org != isp:
        lines.append(f"组织：{org}")
    if asn:
        lines.append(f"ASN：{asn}" + (f"（{asname}）" if asname else ""))
    if reverse:
        lines.append(f"反向 DNS：{reverse}")
    if lat is not None and lon is not None:
        lines.append(f"经纬度：{lat}, {lon}")
    lines.append(
        "属性：代理 {proxy} · 移动网络 {mobile} · 数据中心 {hosting}".format(
            proxy=_yes(data.get("proxy")),
            mobile=_yes(data.get("mobile")),
            hosting=_yes(data.get("hosting")),
        )
    )
    return "\n".join(lines)


def _pick_fonts() -> tuple[str, str]:
    """返回 (正文字体, 标题字体) 路径。"""
    for regular, bold in _FONT_CANDIDATES:
        if Path(regular).exists():
            return regular, bold if Path(bold).exists() else regular
    for pattern in (
        "/usr/share/fonts/**/*CJK*.ttc",
        "/usr/share/fonts/**/wqy*.ttc",
        "/usr/share/fonts/**/*.ttf",
        "/usr/share/fonts/**/*.otf",
    ):
        found = sorted(glob.glob(pattern, recursive=True))
        if found:
            return found[0], found[0]
    raise RuntimeError("系统缺少可用字体（请安装 fonts-noto-cjk）")


def render_ip_card(text: str, title: str = "IP 信息查询") -> bytes:
    """把 /ip 的文本结果渲染成一张 PNG 图片，返回字节（不落盘）。"""
    from PIL import Image, ImageDraw, ImageFont

    regular, bold = _pick_fonts()
    width = 900
    pad = 44
    title_size = 34
    body_size = 26
    line_gap = 14
    font_title = ImageFont.truetype(bold, title_size)
    font_body = ImageFont.truetype(regular, body_size)

    # 按可用宽度逐字换行（对中文/英文/URL 都适用）
    max_text_width = width - pad * 2
    lines: list[str] = []
    for raw_line in (text or "").splitlines() or [""]:
        if not raw_line:
            lines.append("")
            continue
        current = ""
        for ch in raw_line:
            if font_body.getlength(current + ch) <= max_text_width:
                current += ch
            else:
                if current:
                    lines.append(current)
                current = ch
        if current:
            lines.append(current)

    line_height = body_size + line_gap
    header_height = title_size + 34
    height = pad + header_height + 16 + max(len(lines), 1) * line_height + pad - line_gap
    image = Image.new("RGB", (width, height), "#ffffff")
    draw = ImageDraw.Draw(image)

    draw.rectangle([(0, 0), (width, 8)], fill="#2563eb")
    draw.text((pad, pad), title, font=font_title, fill="#111827")
    divider_y = pad + header_height - 14
    draw.line([(pad, divider_y), (width - pad, divider_y)], fill="#e5e7eb", width=2)

    y = pad + header_height + 16
    for line in lines:
        draw.text((pad, y), line, font=font_body, fill="#111827")
        y += line_height

    buf = io.BytesIO()
    image.save(buf, format="PNG", optimize=True)
    return buf.getvalue()


def _in_astrbot_bridge() -> bool:
    """当前是否在 AstrBot 桥接的捕获上下文中执行。"""
    for name, module in list(sys.modules.items()):
        if "astrbot_bridge" in name and name.endswith(".capture"):
            capture_var = getattr(module, "current_capture", None)
            if capture_var is None:
                continue
            try:
                if capture_var.get() is not None:
                    return True
            except Exception:  # noqa: BLE001
                pass
    return False


ip_cmd = on_command("ip", priority=5, block=True)


@ip_cmd.handle()
async def handle_ip(
    bot: Bot,
    event: MessageEvent,
    args: Message = CommandArg(),
):
    raw = args.extract_plain_text().strip()
    # 群组里命令可能带 @botname 后缀，取第一个参数前先去掉 @ 提及
    tokens = raw.split()
    if tokens and tokens[0].startswith("@"):
        tokens = tokens[1:]
    if not tokens:
        await ip_cmd.finish("用法：/ip <IP地址>\n例如：/ip 1.1.1.1 或 /ip 2400:3200::1")
    try:
        ip = validate_ip(tokens[0])
    except ValueError as e:
        await ip_cmd.finish(str(e))

    try:
        text = await query_ip(ip)
    except Exception as e:  # noqa: BLE001
        logger.error(f"IP: 查询失败 {ip}: {e}")
        await ip_cmd.finish(f"查询失败：{e}")

    # 通过 AstrBot 桥接调用时，把结果渲染成图片回传
    if _in_astrbot_bridge():
        try:
            png = render_ip_card(text)
            await bot.send_photo(
                chat_id=event.chat.id,
                photo=("ipinfo.png", png),
                message_thread_id=getattr(event, "message_thread_id", None),
            )
        except Exception as e:  # noqa: BLE001
            logger.warning(f"IP: 渲染/发送图片失败，回退为文字: {e}")
        else:
            await ip_cmd.finish()
    await ip_cmd.finish(text)
