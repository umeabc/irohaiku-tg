# irohaiku-tg

irohaiku_bot：Telegram 图片 / 查询机器人，使用 **Go + telebot v4** 重写。
（旧版 Python / NoneBot2 代码保留在 `plugins/`、`bot.py`、`nonebot2.service`，作为回退。）

## 命令一览

| 命令 | 说明 |
| --- | --- |
| `/start` | 使用说明 |
| `/danbooru` | Danbooru 随机图 |
| `/cosbooru` | Cosbooru（cos.lycore.co）随机图（无 Source） |
| `/setu` | Pixiv（Lolicon）随机图 |
| `/cos` | cosplay 随机图（6 个来源均分权重） |
| `/jk` | JK 随机图（3 个来源均分权重） |
| `/ip` | IP 地址信息查询 |
| `/imgsearch` | 以图搜图 |
| `/saoji` | 隐藏命令：CoserLab / MissKON / Girl Atlas / Danryoku / GalleryEpic 随机图（spoiler） |

隐藏命令：`/help`、`/ping`、`/echo`、`/saoji`，不在 Telegram 菜单中展示。

`/setu`、`/saoji`、`/cos`、`/jk` 支持前置数量（1~9）：`/setu 5`、`/setu 5 r18`、`/saoji 5`、`/cos 9`、`/jk 9`；`/saoji`、`/cos`、`/jk` 多张时合并为一条相册发送（发送前会修正超过 Telegram 图片尺寸限制的图片）。AstrBot 桥接调用 `/cos`、`/jk` 时忽略数量参数，始终只返回一张。

图片上传格式：所有下载到的图片统一处理（JPEG 原样保留；**GIF 不转换**，Telegram 端作为动图发送；PNG / WebP / AVIF / BMP / TIFF 等其它格式解码后转成 JPEG，透明背景铺白，质量 85）。超过 Telegram 照片尺寸限制的 JPEG 会按比例缩放/补边。

获取策略：`/cos`、`/jk`、`/saoji` 按权重选首选来源，首选成功优先采用（保持权重）；其余来源约 1.5 秒后并行作为备份启动，首选失败或超时（JKAPI 42 秒、其它 25 秒）时取首个成功备份；单张整体预算 50 秒。下载遇到 HTTP 404 会自动重抽一张（同一来源最多 3 次）；`/danbooru`、`/cosbooru`、`/setu` 下载遇到 404 也会重抽一次。AstrBot 桥接超时服务端默认 85 秒（AstrBot 插件超时 90 秒）。

## 构建

需要 Go 1.22+：

```bash
go build -tags nodynamic -trimpath -ldflags "-s -w" -o irohaiku-bot ./cmd/irohaiku-bot
```

## 运行

1. 部署目录 `/opt/irohaiku-tg/`：放入 `irohaiku-bot`、`.env`（从 `.env.example` 复制并填写）和 `data/`（可沿用旧的 `danbooru_seen.json`）。
2. 使用 `irohaiku-tg.service` 作为 systemd unit（内存上限 128M / 192M）。
3. `systemctl enable --now irohaiku-tg`。

架构、配置、各命令与 AstrBot 桥接的详细说明见 [brief.md](brief.md)。
