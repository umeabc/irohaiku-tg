# irohaiku-tg

irohaiku_bot 的 NoneBot2 + Telegram 插件集（部署目录 `/opt/nonebot2`）。

## 命令一览

| 命令 | 说明 |
| --- | --- |
| `/start` | 使用说明 |
| `/danbooru` | Danbooru 随机图 |
| `/setu` | Pixiv（Lolicon）随机图 |
| `/cos` | cosplay 随机图 |
| `/jk` | JK 随机图 |
| `/ip` | IP 地址信息查询 |
| `/imgsearch` | 以图搜图 |
| `/saoji` | 隐藏命令：PixiBB / Girl Atlas / Danryoku 随机图（spoiler） |

隐藏命令：`/help`、`/ping`、`/echo`、`/saoji`，不在 Telegram 菜单中展示。

## 快速开始

1. 复制到 `/opt/nonebot2`，安装 `nonebot2[fastapi,httpx]`、`nonebot-adapter-telegram`、`Pillow`。
2. `cp .env.example .env`，填入 Telegram Bot Token 及需要的 API Key。
3. `systemctl enable --now nonebot2`。

配置说明、各插件实现细节、AstrBot 桥接见 [brief.md](brief.md)。
