# nonebot_plugin_astrbot_bridge

[`astrbot_plugin_nonebot_bridge`](../astrbot_plugin_nonebot_bridge/) 的远端子插件：让 NoneBot2（Telegram 机器人）接受 AstrBot 转发的指令，执行后把结果回传。

## 工作原理

插件在 NoneBot 的 FastAPI 应用上注册 `POST /astrbot_bridge/invoke`（路径可配置）。收到请求后：

1. 校验 Bearer Token、指令长度和白名单；
2. 用配置的 Telegram 用户/会话构造一条真实的 Telegram `MessageEvent`（纯文本指令），并标记为“对机器人说”，因此 `to_me()` 规则也会生效；
3. 通过 NoneBot 正常事件管线执行响应器；
4. 用 `Bot.on_calling_api` 钩子拦截本轮执行中的所有发送 API（`send_message`、`send_photo`、`send_media_group`、编辑/删除等），不调用 Telegram，而是记录内容并返回模拟的 API 结果；
5. 把捕获到的文本/图片作为 JSON 返回。

整个过程不会在真实 Telegram 聊天里发送任何消息。并发请求通过 `ContextVar` 隔离各自的捕获状态。

## 安装

环境要求：

- `nonebot2>=2.5.0,<3.0.0`
- `nonebot-adapter-telegram>=0.1.0b20,<0.2.0`（官方适配器）
- `fastapi`/`uvicorn`，NoneBot 使用 FastAPI driver（`DRIVER=~fastapi`）

方式一：把本目录复制到 NoneBot 的 `plugins/` 目录，并在 `pyproject.toml` 中加载：

```toml
[tool.nonebot]
plugins = ["nonebot_plugin_astrbot_bridge"]
```

方式二：在 NoneBot 项目目录安装：

```bash
pip install -e ./nonebot_plugin_astrbot_bridge
```

## 配置

在 NoneBot 的 `.env` / `.env.prod` 中设置。字段名即环境变量名（大写）。完整字段见 [`config.py`](config.py)。

### 必填

```dotenv
# 与 AstrBot 的 token 完全一致
ASTRBOT_BRIDGE_TOKEN=change-me-to-a-long-random-secret

# 执行指令时使用的 Telegram 用户 ID（决定 get_user_id()、SUPERUSER 等权限判断）
ASTRBOT_BRIDGE_USER_ID=123456789

# Telegram 会话 ID；私聊留空或等于 USER_ID，群组填负数会话 ID
ASTRBOT_BRIDGE_CHAT_ID=
ASTRBOT_BRIDGE_CHAT_TYPE=private
```

`ASTRBOT_BRIDGE_CHAT_TYPE` 可选 `private`、`group`、`supergroup`。私聊模式下如果填写了 `ASTRBOT_BRIDGE_CHAT_ID`，它必须等于 `ASTRBOT_BRIDGE_USER_ID`，否则插件会拒绝执行并返回 `not_configured`。

### 推荐

```dotenv
# 允许执行的指令头白名单（去掉命令前缀）。留空表示不限制。
# 与 AstrBot 的 commands 一起使用可形成双重白名单。
ASTRBOT_BRIDGE_ALLOWED_COMMANDS=["weather", "签到"]

# 单次执行超时（秒），应小于 AstrBot 侧 timeout_seconds（默认 AstrBot 30 / 这里 25）
ASTRBOT_BRIDGE_TIMEOUT_SECONDS=25
```

### 可选

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ASTRBOT_BRIDGE_PATH` | `/astrbot_bridge/invoke` | 执行接口路径，改了之后 AstrBot 的 `remote_endpoint` 也要同步改 |
| `ASTRBOT_BRIDGE_HEALTH_PATH` | `/astrbot_bridge/health` | 健康检查 GET 路径（无需鉴权，不泄露敏感信息） |
| `ASTRBOT_BRIDGE_BOT_ID` | 空 | 多个 Telegram bot 时指定 NoneBot bot 的 `self_id`（即 token 冒号前的数字）；留空用第一个已连接的 Telegram bot |
| `ASTRBOT_BRIDGE_CHAT_TITLE` | `AstrBot Bridge` | 群组/超级群事件里的群标题 |
| `ASTRBOT_BRIDGE_USER_NAME` | `AstrBot` | 合成发送者的名字 |
| `ASTRBOT_BRIDGE_USER_USERNAME` | 空 | 合成发送者的 Telegram 用户名（不带 `@` 也可以） |
| `ASTRBOT_BRIDGE_MAX_COMMAND_CHARS` | `4000` | 接受的最大指令字符数 |
| `ASTRBOT_BRIDGE_MAX_RESPONSE_CHARS` | `20000` | 回传文本的最大字符数，超出会截断并加提示 |
| `ASTRBOT_BRIDGE_MAX_IMAGES` | `4` | 单次最多回传的图片数，超出的图片会变为 `[图片]` 占位文本 |
| `ASTRBOT_BRIDGE_MAX_IMAGE_BYTES` | `5242880` | 单张图片最大字节数（从本地路径读取或 base64 数据） |
| `ASTRBOT_BRIDGE_CAPTURE_IMAGES` | `true` | 是否回传图片；关闭后图片位置会变成 `[图片]` 文本 |

> 注意：AstrBot 侧 `token` 与这里的 `ASTRBOT_BRIDGE_TOKEN` 必须一致；如果修改了 `ASTRBOT_BRIDGE_PATH`，AstrBot 的 `remote_endpoint` 要用新路径。

## HTTP 接口

### `POST /astrbot_bridge/invoke`

请求头：

```http
Authorization: Bearer <ASTRBOT_BRIDGE_TOKEN>
Content-Type: application/json
```

请求体：

```json
{
  "command": "/weather 北京",
  "request_id": "可选，原样返回",
  "origin": {"platform": "aiocqhttp", "session": "...", "sender_id": "..."}
}
```

`origin` 仅作为调用来源信息，不会用于确定 Telegram 身份。

成功响应（HTTP 200）：

```json
{
  "ok": true,
  "request_id": "req-1",
  "messages": [
    {"type": "text", "text": "北京：晴"},
    {"type": "image", "url": "https://example.com/a.png"}
  ],
  "elapsed_ms": 123
}
```

图片项也可能是 `{"type": "image", "base64": "..."}`（本地文件/字节图片）。不支持的媒体（视频、文件、语音、贴纸等）会以 `[视频]`、`[文件]`、`[语音]`、`[贴纸]` 之类的文本项出现。

错误响应：

```json
{"ok": false, "error": "错误码", "detail": "可选"}
```

| HTTP | error | 含义 |
| --- | --- | --- |
| 401 | `unauthorized` | Token 缺失或不匹配 |
| 400 | `bad_request` | JSON 无法解析或请求体不是对象 |
| 400 | `empty_command` | 缺少 `command` 或为空 |
| 400/413 | `command_too_long` | 指令超过字符限制或请求体过大 |
| 403 | `command_not_allowed` | 指令不在 `ASTRBOT_BRIDGE_ALLOWED_COMMANDS` 中 |
| 503 | `not_configured` | Token / 用户 ID / 会话配置不完整 |
| 503 | `no_bot` | 没有已连接的 Telegram bot，或指定 `bot_id` 未连接 |
| 504 | `timeout` | 执行超过 `ASTRBOT_BRIDGE_TIMEOUT_SECONDS` |
| 500 | `internal_error` | 执行过程中发生未捕获异常，详情在 NoneBot 日志 |

### `GET /astrbot_bridge/health`

返回 `{"ok":true,"service":"nonebot_plugin_astrbot_bridge","version":"0.2.0"}`，无需鉴权。

## 身份与权限

- 合成事件中的用户 ID 是 `ASTRBOT_BRIDGE_USER_ID`，会话 ID 是 `ASTRBOT_BRIDGE_CHAT_ID`。所有 AstrBot 用户共享这一身份。
- `SUPERUSER` 规则检查 `event.get_user_id()`，因此请把 `ASTRBOT_BRIDGE_USER_ID` 加入 NoneBot 的 `SUPERUSERS`（如果希望远端管理员指令可用）。
- 群组模式会设置 `to_me` 标志，`to_me()` 规则会通过；但事件不包含真实的 @ 提及。
- 指令中如果需要读取真实 Telegram 数据（例如 `get_chat`），会以配置的会话 ID 调用 Telegram API；请填写真实存在的会话 ID。发送类调用全部被拦截，不会外发。

## 已知限制

- 单轮命令：不支持依赖等待下一条用户消息的响应器（`got`、多轮对话）。执行超时后会被取消。
- 合成事件是纯文本消息，不携带引用、附件、相册、位置等上下文。
- `send_photo` 和相册中的照片会被回传；其他媒体（文件、视频、音频、语音、贴纸、位置等）作为占位文本。`send_message` 的文本被完整回传；编辑/删除消息会同步到已捕获结果。
- 指令里主动调用的非发送类 API（例如修改群资料、封禁成员）仍会真实调用 Telegram，请只把可信指令加入白名单。
- 仅支持 Telegram 适配器（`supported_adapters={"~telegram"}`），需要 FastAPI driver 才能注册 HTTP 路由。
- 一个群组事件里的消息 ID 由插件内部生成，不是真实 Telegram 消息 ID。

## 安全建议

- 使用高强度随机 `ASTRBOT_BRIDGE_TOKEN`，并始终保持 `ASTRBOT_BRIDGE_ALLOWED_COMMANDS` 白名单非空。
- 不要在公网直接暴露 NoneBot 端口；如必须，使用 HTTPS 反向代理或 SSH 隧道并限制来源 IP。
- 确保只有 AstrBot 侧能访问 `/astrbot_bridge/invoke`。
- 不要把 `ASTRBOT_BRIDGE_USER_ID` 配置成一个权限过大的账号后对不受信任的用户开放 AstrBot 指令。

## 测试

测试需要 NoneBot2、Telegram 适配器、FastAPI、httpx 和 pytest；测试会在 NoneBot 内注册真实事件响应器并调用真实事件处理管线：

```bash
pip install "nonebot2[fastapi]>=2.5.0,<3.0.0" "nonebot-adapter-telegram>=0.1.0b20,<0.2.0" httpx pytest
python -m pytest nonebot_plugin_astrbot_bridge/tests -q
```

测试会从同级目录导入 AstrBot 侧的 `bridge.py` 做协议端到端校验，因此运行测试时请保持两个插件目录为兄弟目录。
