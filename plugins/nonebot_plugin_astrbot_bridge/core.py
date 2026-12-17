"""Drive the NoneBot2 event pipeline with a synthetic Telegram message."""

from __future__ import annotations

import asyncio
import itertools
import time
from dataclasses import dataclass
from typing import Any

from nonebot.adapters import Bot
from nonebot.message import handle_event

from .capture import (
    CaptureLimits,
    CaptureState,
    EventIdentity,
    current_capture,
)


@dataclass(frozen=True, slots=True)
class InvokeOutcome:
    messages: list[dict[str, str]]
    elapsed_ms: int


_BASE_ID = int(time.time()) % 100_000_000
_UPDATE_IDS = itertools.count(_BASE_ID)
_MESSAGE_IDS = itertools.count(1_000_000)


def build_telegram_event(
    command: str,
    identity: EventIdentity,
) -> Any:
    """Construct a real Telegram ``MessageEvent`` from a bare command string."""

    from nonebot.adapters.telegram.event import Event as TelegramEvent

    user: dict[str, Any] = {
        "id": int(identity.user_id),
        "is_bot": False,
        "first_name": identity.user_name or "AstrBot",
    }
    if identity.user_username:
        user["username"] = identity.user_username.lstrip("@")
    chat: dict[str, Any] = {
        "id": int(identity.chat_id),
        "type": identity.chat_type,
    }
    if identity.chat_type != "private":
        chat["title"] = identity.chat_title or "AstrBot Bridge"
    else:
        chat["first_name"] = identity.user_name or "AstrBot"

    update = {
        "update_id": next(_UPDATE_IDS),
        "message": {
            "message_id": next(_MESSAGE_IDS),
            "date": int(time.time()),
            "chat": chat,
            "from": user,
            "text": command,
        },
    }
    event = TelegramEvent.parse_event(update)
    # A command forwarded from AstrBot is always addressed to the bot, even
    # in a group chat where no literal @bot mention exists.
    try:
        event._tome = True
    except Exception:
        pass
    return event


async def execute_bridge_command(
    bot: Bot,
    command: str,
    identity: EventIdentity,
    limits: CaptureLimits,
    *,
    timeout_seconds: float,
) -> InvokeOutcome:
    """Run ``command`` through NoneBot and return what the bot tried to send."""

    started = time.perf_counter()
    event = build_telegram_event(command, identity)
    capture = CaptureState(identity, limits)
    token = current_capture.set(capture)
    try:
        await asyncio.wait_for(
            handle_event(bot, event),
            timeout=max(0.05, float(timeout_seconds)),
        )
    finally:
        capture.active = False
        current_capture.reset(token)
    elapsed_ms = int((time.perf_counter() - started) * 1000)
    return InvokeOutcome(messages=capture.build_messages(), elapsed_ms=elapsed_ms)
