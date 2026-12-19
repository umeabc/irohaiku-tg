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

图片上传格式：校验格式、尺寸和解码结果（上限 2400 万像素），拒绝网页、损坏图片和超限响应。JPEG 原样保留，**GIF 不转换**，Telegram 端作为动图发送；PNG / WebP / AVIF / BMP / TIFF 等其它格式转 JPEG，透明背景铺白，质量 85。Telegram 超限照片会自动缩放/补边。带 spoiler 的静图发送失败会压缩后带遮挡重试一次，仍失败或动图发送失败时只提示，不降级为无遮挡文档。

## 获取策略

- `/cos`、`/jk`、`/saoji` 先按权重抽取首选来源。约 1.5、4、8 秒各启动一个备份，之后每 4 秒再加一个，已有来源失败会提前补位。保留最先成功的备份，取消其余备份；首选失败或超时（JKAPI 42 秒、其它 25 秒）才使用它。单张总预算 50 秒。
- 多图按请求顺序汇总。`/saoji` 每次最多同时获取 2 张，其他随机图命令最多 3 张。两个 Booru 站各自保持 API 调用间隔至少 1 秒；先临时占用帖子 ID，下载并校验成功后才写入去重记录，失败或取消则释放。
- 下载遇到 404 或无效图片，优先尝试同帖可用的其他规格或镜像，均失败再重抽。三个相册命令同一来源最多抽 3 次；`/danbooru`、`/cosbooru`、`/setu` 最多抽 2 次。查询 API 的无结果响应不触发图片重抽。
- Telegram 和 AstrBot 共享 8 个来源 HTTP / curl 图片下载名额、2 个图片处理名额。yituyu 图片全局串行，单个 IP 完整请求最多 6 秒，排队、DNS 和所有尝试共 20 秒；最近成功且仍在 DNS 答案中的 IP 在 10 分钟内优先。
- AstrBot 桥接服务端默认 85 秒（包含排队，插件超时 90 秒）；响应及日志提供 `queue_ms`、`execution_ms` 和 `elapsed_ms`。

## 构建

需要 Go 1.27.5+，运行 Booru 命令还需要 `curl`：

```bash
go build -tags nodynamic -trimpath -ldflags "-s -w" -o irohaiku-bot ./cmd/irohaiku-bot
```

## 运行

1. 部署目录 `/opt/irohaiku-tg/`：放入 `irohaiku-bot`、`.env`（从 `.env.example` 复制并填写）和 `data/`（可沿用旧的 `danbooru_seen.json`）。
2. 使用 `irohaiku-tg.service` 作为 systemd unit（内存上限 128M / 192M）。
3. `systemctl enable --now irohaiku-tg`。

架构、配置、各命令与 AstrBot 桥接的详细说明见 [brief.md](brief.md)。
