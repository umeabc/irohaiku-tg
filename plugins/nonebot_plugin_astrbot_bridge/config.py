"""Configuration for nonebot-plugin-astrbot-bridge.

Every field can be set from NoneBot's ``.env`` using the upper-case field
name, for example ``ASTRBOT_BRIDGE_TOKEN=...``.
"""

from __future__ import annotations

from typing import Literal

from nonebot import get_plugin_config
from pydantic import BaseModel, Field


class PluginConfig(BaseModel):
    astrbot_bridge_token: str = Field(
        "", description="共享密钥；AstrBot 侧 token 必须与此一致，留空时接口拒绝执行"
    )
    astrbot_bridge_path: str = Field(
        "/astrbot_bridge/invoke", description="执行指令的 HTTP 路径"
    )
    astrbot_bridge_health_path: str = Field(
        "/astrbot_bridge/health", description="健康检查的 GET 路径"
    )
    astrbot_bridge_bot_id: str = Field(
        "", description="可选。多 Telegram bot 时指定 NoneBot bot 的 self_id；留空用第一个"
    )
    astrbot_bridge_user_id: int = Field(
        0, description="执行指令时使用的 Telegram 用户 ID（同时决定 SUPERUSER/权限判断）"
    )
    astrbot_bridge_chat_id: int = Field(
        0, description="Telegram 会话 ID；私聊留 0 则使用 astrbot_bridge_user_id"
    )
    astrbot_bridge_chat_type: Literal["private", "group", "supergroup"] = Field(
        "private", description="Telegram 会话类型"
    )
    astrbot_bridge_chat_title: str = Field(
        "AstrBot Bridge", description="群组/超级群会话标题，仅用于合成事件"
    )
    astrbot_bridge_user_name: str = Field(
        "AstrBot", description="合成事件中发送者的名字"
    )
    astrbot_bridge_user_username: str = Field(
        "", description="可选。合成事件中发送者的 Telegram username"
    )
    astrbot_bridge_allowed_commands: list[str] = Field(
        default_factory=list,
        description="可执行的指令白名单（指令头，如 weather、签到）。留空表示不限制",
    )
    astrbot_bridge_timeout_seconds: float = Field(
        25.0, gt=0, le=300, description="单次指令执行超时（秒）"
    )
    astrbot_bridge_max_command_chars: int = Field(
        4000, ge=1, le=100000, description="接受的指令最大字符数"
    )
    astrbot_bridge_max_response_chars: int = Field(
        20000, ge=1, le=500000, description="回传文本的最大字符数"
    )
    astrbot_bridge_max_images: int = Field(
        4, ge=0, le=30, description="单次最多回传的图片数量"
    )
    astrbot_bridge_max_image_bytes: int = Field(
        5 * 1024 * 1024,
        ge=0,
        le=50 * 1024 * 1024,
        description="单张图片最大字节数（本地路径/字节）",
    )
    astrbot_bridge_capture_images: bool = Field(
        True, description="是否回传图片；关闭后图片用 [图片] 文本代替"
    )


plugin_config: PluginConfig = get_plugin_config(PluginConfig)
