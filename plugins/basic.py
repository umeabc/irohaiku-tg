import os
import platform
import shutil
import time
from importlib import metadata

import httpx
from nonebot import on_command
from nonebot.adapters.telegram import Message
from nonebot.log import logger
from nonebot.params import CommandArg

BOT_START = time.monotonic()
MIB = 1024 * 1024
GIB = 1024 * MIB

# 公网 IP 缓存（内存中，10 分钟刷新一次）
_PUBLIC_IP: str | None = None
_PUBLIC_IP_TS = 0.0
_IP_CACHE_SECONDS = 600

WELCOME = (
    "本机器人不对外，使用中任何问题请找 @irohaumegiri\n"
    "可用命令：\n"
    "/danbooru - 随机发一张 Danbooru 图片\n"
    "/setu - 随机发一张 Pixiv 图片\n"
    "/cos - 随机发一张 cosplay 图片\n"
    "/jk - 随机发一张 JK 图片\n"
    "/ip - 查询 IP 地址信息\n"
    "/imgsearch - 以图搜图"
)

start = on_command("start", priority=5, block=True)
help_cmd = on_command("help", priority=5, block=True)
ping = on_command("ping", priority=5, block=True)
echo = on_command("echo", priority=5, block=True)


def _fmt_size(num_bytes: float) -> str:
    if num_bytes >= GIB:
        return f"{num_bytes / GIB:.1f} GiB"
    return f"{num_bytes / MIB:.0f} MiB"


def _fmt_duration(seconds: float) -> str:
    seconds = int(seconds)
    days, rem = divmod(seconds, 86400)
    hours, rem = divmod(rem, 3600)
    minutes, secs = divmod(rem, 60)
    parts: list[str] = []
    if days:
        parts.append(f"{days}天")
    if hours:
        parts.append(f"{hours}小时")
    if minutes:
        parts.append(f"{minutes}分")
    if not parts:
        parts.append(f"{secs}秒")
    return " ".join(parts)


def _read_meminfo() -> dict[str, int]:
    info: dict[str, int] = {}
    with open("/proc/meminfo", encoding="utf-8") as f:
        for line in f:
            key, _, rest = line.partition(":")
            value = rest.strip().split()[0]
            if value.isdigit():
                info[key] = int(value) * 1024  # kB -> bytes
    return info


def _mask_ip(ip: str) -> str:
    """脱敏 IP：IPv4 只保留前两段，IPv6 只保留前两段。"""
    ip = ip.strip()
    if ":" in ip:
        parts = [p for p in ip.split(":") if p]
        head = ":".join(parts[:2]) if len(parts) >= 2 else (parts[0] if parts else "")
        return f"{head}:*:*:*:*:*:*" if head else "***"
    parts = ip.split(".")
    if len(parts) == 4 and all(p.isdigit() for p in parts):
        return f"{parts[0]}.{parts[1]}.***.***"
    return "***"


async def _get_public_ip() -> str | None:
    global _PUBLIC_IP, _PUBLIC_IP_TS
    now = time.monotonic()
    if _PUBLIC_IP is not None and now - _PUBLIC_IP_TS < _IP_CACHE_SECONDS:
        return _PUBLIC_IP
    try:
        async with httpx.AsyncClient(
            timeout=5.0,
            headers={"User-Agent": "irohaiku-telegram-bot/1.0"},
        ) as client:
            resp = await client.get("https://api.ipify.org?format=json")
        if resp.status_code == 200:
            ip = str(resp.json().get("ip") or "").strip()
            if ip:
                _PUBLIC_IP, _PUBLIC_IP_TS = ip, now
                return ip
    except Exception as e:  # noqa: BLE001
        logger.debug(f"获取公网 IP 失败: {e}")
    return None


def _get_os_pretty() -> str:
    try:
        os_release = platform.freedesktop_os_release()
        return os_release.get("PRETTY_NAME") or platform.platform()
    except Exception:  # noqa: BLE001
        return platform.platform()


async def _collect_status() -> str:
    lines: list[str] = []

    try:
        lines.append(f"系统：{_get_os_pretty()}")
        lines.append(f"内核：{platform.release()}")
    except Exception:  # noqa: BLE001
        pass

    try:
        with open("/proc/uptime", encoding="utf-8") as f:
            uptime = float(f.read().split()[0])
        lines.append(f"运行时间：{_fmt_duration(uptime)}")
    except Exception:  # noqa: BLE001
        pass

    try:
        load1, load5, load15 = os.getloadavg()
        lines.append(
            f"CPU：{os.cpu_count() or '?'} 核 · 负载 {load1:.2f} / {load5:.2f} / {load15:.2f}"
        )
    except Exception:  # noqa: BLE001
        pass

    try:
        mem = _read_meminfo()
        total = mem.get("MemTotal", 0)
        avail = mem.get("MemAvailable", mem.get("MemFree", 0))
        used = max(total - avail, 0)
        if total:
            lines.append(
                f"内存：{_fmt_size(used)} / {_fmt_size(total)}（{used / total * 100:.1f}%）"
            )
        swap_total = mem.get("SwapTotal", 0)
        if swap_total:
            swap_used = max(swap_total - mem.get("SwapFree", 0), 0)
            lines.append(
                f"Swap：{_fmt_size(swap_used)} / {_fmt_size(swap_total)}（{swap_used / swap_total * 100:.1f}%）"
            )
        else:
            lines.append("Swap：未启用")
    except Exception:  # noqa: BLE001
        pass

    try:
        disk = shutil.disk_usage("/")
        lines.append(
            f"磁盘 /：{_fmt_size(disk.used)} / {_fmt_size(disk.total)}（{disk.used / disk.total * 100:.1f}%）"
        )
    except Exception:  # noqa: BLE001
        pass

    lines.append(f"Bot 运行时间：{_fmt_duration(time.monotonic() - BOT_START)}")

    try:
        nb_version = metadata.version("nonebot2")
    except Exception:  # noqa: BLE001
        nb_version = "未知"
    lines.append(f"Python：{platform.python_version()} · NoneBot：{nb_version}")

    ip = await _get_public_ip()
    if ip:
        lines.append(f"公网 IP：{_mask_ip(ip)}（已脱敏）")
    else:
        lines.append("公网 IP：暂时无法获取")

    return "\n".join(lines)


@start.handle()
async def _():
    await start.finish(WELCOME)


@help_cmd.handle()
async def _():
    await help_cmd.finish(WELCOME)


@ping.handle()
async def _():
    try:
        text = await _collect_status()
    except Exception as e:  # noqa: BLE001
        logger.error(f"获取服务器信息失败: {e}")
        await ping.finish(f"获取服务器信息失败：{e}")
    await ping.finish(text)


@echo.handle()
async def _(args: Message = CommandArg()):
    text = args.extract_plain_text().strip()
    if not text:
        await echo.finish("用法：/echo <文本>")
    await echo.finish(text)
