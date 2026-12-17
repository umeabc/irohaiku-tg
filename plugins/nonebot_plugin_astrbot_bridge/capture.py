"""Capture NoneBot API sends instead of delivering them to Telegram.

The bridge drives the normal NoneBot event pipeline, so every plugin response
still goes through its usual ``send``/``finish`` calls.  A ``Bot.on_calling_api``
hook is used to intercept those calls and return plausible mock results,
which means plugins never talk to—and never accidentally post into—the real
Telegram chat configured for the bridge.
"""

from __future__ import annotations

import base64
import os
import re
import time
from contextvars import ContextVar
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from urllib.parse import unquote, urlsplit
from urllib.request import url2pathname

from nonebot.adapters import Bot
from nonebot.exception import MockApiException


@dataclass(frozen=True, slots=True)
class EventIdentity:
    user_id: int
    chat_id: int
    chat_type: str = "private"
    chat_title: str = "AstrBot Bridge"
    user_name: str = "AstrBot"
    user_username: str = ""


@dataclass(frozen=True, slots=True)
class CaptureLimits:
    max_response_chars: int = 20000
    max_images: int = 4
    max_image_bytes: int = 5 * 1024 * 1024
    capture_images: bool = True


@dataclass(slots=True)
class CapturedMessage:
    message_id: int
    text: str = ""
    image: dict[str, str] | None = None


_TRUNCATION_NOTICE = "（响应过长，已截断）"
_PAYLOAD_TEXT_KEYS = ("text", "caption")


def _as_str(value: Any) -> str:
    return value if isinstance(value, str) else ""


def _as_int(value: Any) -> int | None:
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value
    if isinstance(value, str):
        try:
            return int(value)
        except ValueError:
            return None
    return None


def _normalise_api_name(api: str) -> str:
    """Accept both ``send_message`` and ``sendMessage`` from API hooks."""

    return re.sub(r"(?<!^)(?=[A-Z])", "_", str(api)).lower()


def _file_uri_to_path(value: str) -> str:
    if value.startswith("file://"):
        parsed = urlsplit(value)
        raw_path = unquote(parsed.path)
        if parsed.netloc and parsed.netloc.lower() != "localhost":
            raw_path = f"//{parsed.netloc}{raw_path}"
    else:
        raw_path = value
    return url2pathname(raw_path) if value.startswith("file://") else raw_path


# API methods that only send a text/caption or a media item.
_TEXT_SEND_APIS = {"send_message"}
_MEDIA_SEND_APIS: dict[str, tuple[str | None, str, bool]] = {
    "send_photo": ("photo", "[图片]", True),
    "send_audio": ("audio", "[音频]", False),
    "send_document": ("document", "[文件]", False),
    "send_video": ("video", "[视频]", False),
    "send_animation": ("animation", "[动画]", False),
    "send_voice": ("voice", "[语音]", False),
    "send_video_note": ("video_note", "[视频]", False),
    "send_sticker": ("sticker", "[贴纸]", False),
    "send_invoice": (None, "[账单]", False),
    "send_game": (None, "[游戏]", False),
    "send_paid_media": (None, "[付费媒体]", False),
}
_SPECIAL_SEND_APIS = {
    "send_location",
    "send_venue",
    "send_contact",
    "send_poll",
    "send_dice",
    "send_media_group",
}
_EDIT_MESSAGE_APIS = {
    "edit_message_text",
    "edit_message_caption",
    "edit_message_media",
    "edit_message_live_location",
    "edit_message_reply_markup",
}
_DELETE_MESSAGE_APIS = {"delete_message", "delete_messages"}
_SILENT_ACTION_APIS = {
    "send_chat_action",
    "set_message_reaction",
    "answer_callback_query",
}
_COPY_FORWARD_APIS = {
    "forward_message",
    "forward_messages",
    "copy_message",
    "copy_messages",
}
_INTERCEPTED_APIS = (
    _TEXT_SEND_APIS
    | set(_MEDIA_SEND_APIS)
    | _SPECIAL_SEND_APIS
    | _EDIT_MESSAGE_APIS
    | _DELETE_MESSAGE_APIS
    | _SILENT_ACTION_APIS
    | _COPY_FORWARD_APIS
)


def _is_intercepted(name: str) -> bool:
    return name in _INTERCEPTED_APIS or name.startswith("send_")


class CaptureState:
    """Mutable state for one in-flight bridge invocation."""

    def __init__(
        self,
        identity: EventIdentity,
        limits: CaptureLimits,
    ) -> None:
        self.identity = identity
        self.limits = limits
        self.active = True
        self.messages: list[CapturedMessage] = []
        self._by_id: dict[int, CapturedMessage] = {}
        self._next_id = 900_000_000
        self._image_count = 0

    # ---- recording helpers ------------------------------------------------

    def _new_message_id(self) -> int:
        self._next_id += 1
        return self._next_id

    def _record(
        self,
        *,
        text: str = "",
        image: dict[str, str] | None = None,
    ) -> int:
        message_id = self._new_message_id()
        record = CapturedMessage(message_id=message_id, text=text, image=image)
        self.messages.append(record)
        self._by_id[message_id] = record
        return message_id

    def _find(self, message_id: int | None) -> CapturedMessage | None:
        if message_id is None:
            return None
        return self._by_id.get(message_id)

    def _edit_text(self, message_id: int | None, text: Any) -> None:
        record = self._find(message_id)
        if record is not None and isinstance(text, str):
            record.text = text

    def _delete(self, message_id: int | None) -> None:
        record = self._find(message_id)
        if record is None:
            return
        self._by_id.pop(record.message_id, None)
        self.messages = [m for m in self.messages if m is not record]

    # ---- images -----------------------------------------------------------

    def _extract_image(self, value: Any) -> dict[str, str] | None:
        if not self.limits.capture_images or self.limits.max_images <= 0:
            return None
        if self._image_count >= self.limits.max_images:
            return None
        if value is None:
            return None

        data: bytes | None = None
        string_value: str | None = None
        if isinstance(value, (bytes, bytearray, memoryview)):
            data = bytes(value)
        elif isinstance(value, tuple) and len(value) == 2 and isinstance(
            value[1], (bytes, bytearray, memoryview)
        ):
            data = bytes(value[1])
        elif isinstance(value, (str, os.PathLike)):
            string_value = os.fspath(value)
        else:
            return None

        if data is not None:
            if not data or len(data) > self.limits.max_image_bytes:
                return None
            self._image_count += 1
            return {
                "base64": base64.b64encode(data).decode("ascii"),
            }

        assert string_value is not None
        text = string_value.strip()
        if not text:
            return None
        if text.startswith(("http://", "https://")):
            self._image_count += 1
            return {"url": text}
        if text.startswith("base64://"):
            encoded = text[len("base64://") :].strip()
            if encoded and self._encoded_size_ok(encoded):
                self._image_count += 1
                return {"base64": encoded}
            return None
        if text.startswith("data:image/") and "," in text:
            encoded = text.split(",", 1)[1].strip()
            if encoded and self._encoded_size_ok(encoded):
                self._image_count += 1
                return {"base64": encoded}
            return None
        path_text = _file_uri_to_path(text) if text.startswith("file://") else text
        try:
            path = Path(path_text).expanduser()
            if not path.is_file():
                return None
            if path.stat().st_size > self.limits.max_image_bytes:
                return None
            data = path.read_bytes()
        except OSError:
            return None
        if not data or len(data) > self.limits.max_image_bytes:
            return None
        self._image_count += 1
        return {"base64": base64.b64encode(data).decode("ascii")}

    def _encoded_size_ok(self, encoded: str) -> bool:
        # Rough decoded-size upper bound; avoids decoding just to measure.
        return (len(encoded) * 3) // 4 <= self.limits.max_image_bytes

    def _record_media(
        self,
        value: Any,
        caption: str,
        placeholder: str,
        image_capable: bool,
    ) -> int:
        image: dict[str, str] | None = None
        if image_capable:
            image = self._extract_image(value)
        if image is None:
            if caption:
                return self._record(text=f"{caption}\n{placeholder}")
            return self._record(text=placeholder)
        return self._record(text=caption, image=image)

    # ---- API result mocks -------------------------------------------------

    def _fake_chat(self, data: dict[str, Any]) -> dict[str, Any]:
        raw_chat_id = data.get("chat_id")
        chat_id = _as_int(raw_chat_id)
        if chat_id is None:
            chat_id = self.identity.chat_id
        if chat_id == self.identity.chat_id:
            chat_type = self.identity.chat_type
        else:
            chat_type = "private"
        chat: dict[str, Any] = {"id": chat_id, "type": chat_type}
        if chat_type != "private":
            chat["title"] = self.identity.chat_title or "AstrBot Bridge"
        return chat

    def _fake_message(self, data: dict[str, Any], message_id: int, text: str = ""):
        from nonebot.adapters.telegram.model import Message as TelegramMessage

        payload: dict[str, Any] = {
            "message_id": message_id,
            "date": int(time.time()),
            "chat": self._fake_chat(data),
        }
        if text:
            payload["text"] = text
        return TelegramMessage.model_validate(payload)

    def _fake_message_id(self, message_id: int):
        from nonebot.adapters.telegram.model import MessageId

        return MessageId(message_id=message_id)

    def _mock_result(
        self,
        name: str,
        data: dict[str, Any],
        *,
        message_id: int | None = None,
        message_ids: list[int] | None = None,
        text: str = "",
    ) -> Any:
        ids = message_ids if message_ids is not None else [message_id or 0]
        if not text and name == "send_message":
            text = _as_str(data.get("text"))
        if name in _SILENT_ACTION_APIS or name in _EDIT_MESSAGE_APIS | _DELETE_MESSAGE_APIS:
            return True
        if name in {"copy_message"}:
            return self._fake_message_id(ids[0])
        if name in {"copy_messages", "forward_messages"}:
            return [self._fake_message_id(mid) for mid in ids]
        if name == "send_media_group":
            return [self._fake_message(data, mid) for mid in ids]
        return self._fake_message(data, ids[0], text)

    # ---- API interception -------------------------------------------------

    def intercept(self, api: str, data: dict[str, Any]) -> tuple[bool, Any]:
        """Return ``(handled, result)`` for an outgoing bot API call."""

        name = _normalise_api_name(api)
        if not _is_intercepted(name):
            return False, None

        # A capture that has already returned may still be referenced by a
        # background task spawned from the command.  Keep blocking its sends
        # (so nothing leaks into a real chat) but do not add them to a reply.
        if not self.active:
            return True, self._mock_result(name, data)

        if name in _TEXT_SEND_APIS:
            text = _as_str(data.get("text"))
            message_id = self._record(text=text)
            return True, self._mock_result(name, data, message_id=message_id)

        if name in _MEDIA_SEND_APIS:
            field_name, placeholder, image_capable = _MEDIA_SEND_APIS[name]
            caption = _as_str(data.get("caption"))
            value = data.get(field_name) if field_name else None
            message_id = self._record_media(
                value, caption, placeholder, image_capable
            )
            return True, self._mock_result(name, data, message_id=message_id)

        if name == "send_media_group":
            ids: list[int] = []
            media = data.get("media")
            if isinstance(media, (list, tuple)):
                for media_item in media:
                    if isinstance(media_item, dict):
                        media_type = _as_str(media_item.get("type"))
                        caption = _as_str(media_item.get("caption"))
                        value = media_item.get("media")
                    else:
                        media_type = _as_str(getattr(media_item, "type", ""))
                        caption = _as_str(getattr(media_item, "caption", ""))
                        value = getattr(media_item, "media", None)
                    placeholders = {
                        "photo": "[图片]",
                        "video": "[视频]",
                        "audio": "[音频]",
                        "document": "[文件]",
                    }
                    placeholder = placeholders.get(media_type, "[媒体]")
                    ids.append(
                        self._record_media(
                            value,
                            caption,
                            placeholder,
                            media_type == "photo",
                        )
                    )
            if not ids:
                ids.append(self._record(text="[媒体组消息]"))
            return True, self._mock_result(name, data, message_ids=ids)

        if name in _SPECIAL_SEND_APIS:
            placeholder = {
                "send_location": "[位置]",
                "send_venue": "[地点]",
                "send_contact": "[联系人]",
                "send_poll": "[投票]",
                "send_dice": "[骰子]",
            }.get(name, "[消息]")
            if name == "send_poll":
                question = _as_str(data.get("question"))
                if question:
                    placeholder = f"[投票] {question}"
            message_id = self._record(text=placeholder)
            return True, self._mock_result(name, data, message_id=message_id)

        if name in _EDIT_MESSAGE_APIS:
            message_id = _as_int(data.get("message_id"))
            if name == "edit_message_text":
                self._edit_text(message_id, data.get("text"))
            elif name == "edit_message_caption":
                self._edit_text(message_id, data.get("caption"))
            elif name == "edit_message_media":
                record = self._find(message_id)
                if record is not None:
                    media = data.get("media")
                    if isinstance(media, dict):
                        media_type = _as_str(media.get("type"))
                        value = media.get("media")
                        caption = media.get("caption")
                    else:
                        media_type = _as_str(getattr(media, "type", ""))
                        value = getattr(media, "media", None)
                        caption = getattr(media, "caption", None)
                    if isinstance(caption, str):
                        record.text = caption
                    image = self._extract_image(value) if media_type == "photo" else None
                    if image is not None:
                        record.image = image
                    elif media_type and not record.image:
                        record.text = record.text or "[媒体]"
            return True, True

        if name in _DELETE_MESSAGE_APIS:
            if name == "delete_message":
                self._delete(_as_int(data.get("message_id")))
            else:
                raw_ids = data.get("message_ids")
                if isinstance(raw_ids, (list, tuple)):
                    for raw_id in raw_ids:
                        self._delete(_as_int(raw_id))
            return True, True

        if name in _SILENT_ACTION_APIS:
            return True, True

        if name in _COPY_FORWARD_APIS:
            label = "[转发的消息]" if name.startswith("forward") else "[复制的消息]"
            message_ids: list[int] = []
            if name.endswith("messages"):
                raw_ids = data.get("message_ids")
                count = len(raw_ids) if isinstance(raw_ids, (list, tuple)) else 1
                for _ in range(max(1, count)):
                    message_ids.append(self._record(text=label))
            else:
                message_ids.append(self._record(text=label))
            return True, self._mock_result(name, data, message_ids=message_ids)

        # Unknown future ``send_*`` API: keep it away from Telegram.
        message_id = self._record(text="[远端发送了暂不支持捕获的消息]")
        return True, self._mock_result(name, data, message_id=message_id)

    # ---- serialisation ----------------------------------------------------

    def build_messages(self) -> list[dict[str, str]]:
        items: list[dict[str, str]] = []
        remaining = max(1, self.limits.max_response_chars)
        truncated = False
        for record in self.messages:
            if record.image:
                items.append({"type": "image", **record.image})
            if not record.text:
                continue
            if remaining <= 0:
                truncated = True
                break
            text = record.text
            if len(text) > remaining:
                text = text[:remaining]
                truncated = True
            if text:
                items.append({"type": "text", "text": text})
                remaining -= len(text)
        if truncated:
            items.append({"type": "text", "text": _TRUNCATION_NOTICE})
        return items


current_capture: ContextVar[CaptureState | None] = ContextVar(
    "astrbot_bridge_capture", default=None
)


@Bot.on_calling_api
async def _intercept_outgoing_api(bot: Bot, api: str, data: dict[str, Any]) -> None:
    capture = current_capture.get()
    if capture is None:
        return
    handled, result = capture.intercept(api, data)
    if handled:
        raise MockApiException(result)
