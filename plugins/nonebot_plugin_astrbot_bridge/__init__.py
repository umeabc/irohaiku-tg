"""NoneBot2 companion bridge for astrbot_plugin_nonebot_bridge.

The plugin adds an authenticated HTTP endpoint to NoneBot's FastAPI app.  A
request creates a synthetic Telegram message event, runs it through the normal
NoneBot matcher pipeline as the configured Telegram operator, captures the
plugin replies instead of sending them to Telegram, and returns them as JSON.
"""

from __future__ import annotations

import asyncio
import secrets
import time
import uuid
from typing import Any

from nonebot import get_bots, get_driver, logger
from nonebot.plugin import PluginMetadata

from .capture import CaptureLimits, EventIdentity
from .config import PluginConfig, plugin_config
from .core import build_telegram_event, execute_bridge_command

try:
    from fastapi import Request
    from fastapi.responses import JSONResponse
except ImportError:  # pragma: no cover - route registration reports this clearly
    Request = Any  # type: ignore[assignment,misc]
    JSONResponse = None  # type: ignore[assignment]

__plugin_name__ = "nonebot-plugin-astrbot-bridge"

__plugin_meta__ = PluginMetadata(
    name="astrbot-bridge",
    description="接受 AstrBot 转发的指令，在当前 NoneBot2/Telegram bot 中执行并回传结果",
    usage=(
        "配置 ASTRBOT_BRIDGE_TOKEN、ASTRBOT_BRIDGE_USER_ID、ASTRBOT_BRIDGE_CHAT_ID 后，"
        "由 AstrBot 的 astrbot_plugin_nonebot_bridge 调用 /astrbot_bridge/invoke。"
    ),
    type="application",
    config=PluginConfig,
    supported_adapters={"~telegram"},
)

_MAX_BODY_BYTES = 256 * 1024
_INVOKE_SEMAPHORE = asyncio.Semaphore(4)
_INTERNAL_ERROR = "internal_error"


def _normalise_path(value: str, default: str) -> str:
    path = (value or "").strip() or default
    if not path.startswith("/"):
        path = "/" + path
    return path


def _identity(config: PluginConfig) -> EventIdentity:
    chat_id = config.astrbot_bridge_chat_id or config.astrbot_bridge_user_id
    return EventIdentity(
        user_id=config.astrbot_bridge_user_id,
        chat_id=chat_id,
        chat_type=config.astrbot_bridge_chat_type,
        chat_title=config.astrbot_bridge_chat_title,
        user_name=config.astrbot_bridge_user_name,
        user_username=config.astrbot_bridge_user_username,
    )


def _config_error(config: PluginConfig) -> str | None:
    if not config.astrbot_bridge_token:
        return "ASTRBOT_BRIDGE_TOKEN 未配置"
    if config.astrbot_bridge_user_id <= 0:
        return "ASTRBOT_BRIDGE_USER_ID 必须是正整数"
    chat_id = config.astrbot_bridge_chat_id or config.astrbot_bridge_user_id
    if config.astrbot_bridge_chat_type == "private" and chat_id != config.astrbot_bridge_user_id:
        return "私聊模式下 ASTRBOT_BRIDGE_CHAT_ID 应留空或等于 ASTRBOT_BRIDGE_USER_ID"
    return None


def _command_head(command: str) -> str:
    """Return the command head without NoneBot command-start prefixes."""

    text = command.strip()
    try:
        starts = get_driver().config.command_start
    except Exception:
        starts = {"/"}
    for prefix in sorted((p for p in starts if p), key=len, reverse=True):
        if text.startswith(prefix):
            text = text[len(prefix) :].lstrip()
            break
    return text.split(None, 1)[0] if text else ""


def _allowed_command(config: PluginConfig, command: str) -> bool:
    allowed = {
        _command_head(str(entry))
        for entry in config.astrbot_bridge_allowed_commands
        if str(entry).strip()
    }
    allowed_cf = {item.casefold() for item in allowed if item}
    if not allowed_cf:
        return True
    return _command_head(command).casefold() in allowed_cf


def _select_bot(bot_id: str):
    bots = []
    for bot in get_bots().values():
        if getattr(bot, "type", "") == "Telegram":
            bots.append(bot)
    if bot_id:
        for bot in bots:
            if str(bot.self_id) == str(bot_id):
                return bot, None
        return None, "指定的 Telegram bot 未连接"
    if not bots:
        return None, "没有已连接的 Telegram bot"
    return bots[0], None


def _bearer_token(header: str) -> str:
    prefix = "Bearer "
    if not header.startswith(prefix):
        return ""
    return header[len(prefix) :].strip()


async def _health(_request: Request) -> Any:
    return JSONResponse(
        {"ok": True, "service": "nonebot_plugin_astrbot_bridge", "version": "0.2.0"}
    )


def _error_response(status: int, code: str, detail: str = "") -> Any:
    body: dict[str, Any] = {"ok": False, "error": code}
    if detail:
        body["detail"] = detail
    return JSONResponse(body, status_code=status)


async def _invoke(request: Request) -> Any:
    """FastAPI endpoint handler (kept module-level so tests can call it)."""

    config = plugin_config
    config_problem = _config_error(config)
    if config_problem is not None:
        logger.warning(f"[astrbot-bridge] 配置不完整：{config_problem}")
        return _error_response(503, "not_configured", "bridge is not configured")

    provided = _bearer_token(request.headers.get("authorization", ""))
    if not provided or not secrets.compare_digest(provided, config.astrbot_bridge_token):
        return _error_response(401, "unauthorized")

    content_length = request.headers.get("content-length")
    if content_length:
        try:
            if int(content_length) > _MAX_BODY_BYTES:
                return _error_response(413, "command_too_long")
        except ValueError:
            pass
    try:
        raw_body = await request.body()
    except Exception:
        return _error_response(400, "bad_request")
    if len(raw_body) > _MAX_BODY_BYTES:
        return _error_response(413, "command_too_long")
    try:
        import json

        payload = json.loads(raw_body.decode("utf-8"))
    except Exception:
        return _error_response(400, "bad_request")
    if not isinstance(payload, dict):
        return _error_response(400, "bad_request")

    raw_command = payload.get("command")
    if not isinstance(raw_command, str) or not raw_command.strip():
        return _error_response(400, "empty_command")
    command = raw_command.strip()
    if len(command) > config.astrbot_bridge_max_command_chars:
        return _error_response(400, "command_too_long")
    if not _allowed_command(config, command):
        return _error_response(403, "command_not_allowed")

    raw_request_id = payload.get("request_id")
    request_id = (
        str(raw_request_id).strip()[:128]
        if isinstance(raw_request_id, str) and raw_request_id.strip()
        else uuid.uuid4().hex
    )
    bot, bot_error = _select_bot(config.astrbot_bridge_bot_id)
    if bot is None:
        return _error_response(503, "no_bot", bot_error or "no Telegram bot connected")

    identity = _identity(config)
    limits = CaptureLimits(
        max_response_chars=config.astrbot_bridge_max_response_chars,
        max_images=config.astrbot_bridge_max_images,
        max_image_bytes=config.astrbot_bridge_max_image_bytes,
        capture_images=config.astrbot_bridge_capture_images,
    )
    started = time.perf_counter()
    try:
        async with _INVOKE_SEMAPHORE:
            outcome = await asyncio.wait_for(
                execute_bridge_command(
                    bot,
                    command,
                    identity,
                    limits,
                    timeout_seconds=config.astrbot_bridge_timeout_seconds,
                ),
                timeout=config.astrbot_bridge_timeout_seconds + 1.0,
            )
    except asyncio.TimeoutError:
        logger.warning(
            f"[astrbot-bridge] 指令执行超时 request_id={request_id} head={_command_head(command)!r}"
        )
        return _error_response(504, "timeout")
    except asyncio.CancelledError:
        raise
    except Exception:
        logger.exception(
            f"[astrbot-bridge] 指令执行异常 request_id={request_id} head={_command_head(command)!r}"
        )
        return _error_response(500, _INTERNAL_ERROR)

    elapsed_ms = int((time.perf_counter() - started) * 1000)
    logger.info(
        f"[astrbot-bridge] 执行完成 request_id={request_id} head={_command_head(command)!r} "
        f"items={len(outcome.messages)} elapsed_ms={elapsed_ms}"
    )
    return JSONResponse(
        {
            "ok": True,
            "request_id": request_id,
            "messages": outcome.messages,
            "elapsed_ms": elapsed_ms,
        }
    )


@get_driver().on_startup
async def _setup_routes() -> None:
    try:
        import nonebot

        app = nonebot.get_app()
        add_route = getattr(app, "add_api_route", None)
        if add_route is None:
            raise RuntimeError("NoneBot 当前 driver 不是 FastAPI")
    except Exception as exc:
        logger.error(
            "[astrbot-bridge] 无法注册 HTTP 路由：请使用 FastAPI driver（如 driver=~fastapi）。"
            f" 原因：{exc}"
        )
        return

    invoke_path = _normalise_path(
        plugin_config.astrbot_bridge_path, "/astrbot_bridge/invoke"
    )
    health_path = _normalise_path(
        plugin_config.astrbot_bridge_health_path, "/astrbot_bridge/health"
    )
    if invoke_path == "/" or health_path == "/" or invoke_path == health_path:
        logger.error(
            "[astrbot-bridge] 路由配置无效：ASTRBOT_BRIDGE_PATH 与健康检查路径必须是非根路径且不能相同"
        )
        return

    routes = {getattr(route, "path", None) for route in getattr(app, "routes", [])}
    if invoke_path not in routes:
        add_route(invoke_path, _invoke, methods=["POST"])
    if health_path not in routes:
        add_route(health_path, _health, methods=["GET"])

    config_problem = _config_error(plugin_config)
    if config_problem is not None:
        logger.warning(
            f"[astrbot-bridge] 插件已加载，但 {config_problem}；接口会返回 503 直到配置完成"
        )
    else:
        logger.success(
            f"[astrbot-bridge] HTTP 接口已注册：POST {invoke_path}，GET {health_path}"
        )
