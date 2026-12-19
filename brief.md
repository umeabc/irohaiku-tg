# NoneBot2 Telegram Bot（/opt/nonebot2）

> **Go 版（当前部署）**：`cmd/irohaiku-bot` 使用 Go + telebot v4 重写，部署目录 `/opt/irohaiku-tg`，systemd unit `irohaiku-tg.service`，`.env` 变量与下文完全一致。构建：`go build -tags nodynamic -trimpath -ldflags "-s -w" -o irohaiku-bot ./cmd/irohaiku-bot`（`nodynamic` 让 AVIF 解码走纯 Go WASM 路径，避免 purego 在 Linux 上依赖 glibc 的 libdl；Alpine 必须带此 tag）。
> 下文保留原 Python / NoneBot2 版的说明；命令、文案、菜单、spoiler、AstrBot 桥接协议与配置项二者保持一致。区别仅在于实现与内存：Go 版空闲约 8~16MB（cgroup 约 8MB），Python 版约 73~91MB。
> Go 版结构：`cmd/irohaiku-bot`（入口）、`internal/core`（命令模型）、`internal/commands`（各命令）、`internal/sources`（各站点抓取/API）、`internal/telegram`（telebot 前端）、`internal/bridge`（AstrBot 桥接 HTTP）、`internal/config`（`.env` 解析）。
>
> Go 版以 [README 的获取策略](README.md#获取策略) 为准：先验证图片，再保留 JPEG / GIF 或转成 JPEG（透明背景铺白，质量 85）。无法解码或超过 2400 万像素则换图。Telegram 超限照片按比例缩放/补边；剧透媒体不回退到文档。下载并发上限 8，图片处理上限 2；每条多图命令并发获取最多 3 张（`/saoji` 2 张），按请求顺序整理。桥接的 85 秒预算包含排队时间。

- Python 3.13 虚拟环境：`/opt/nonebot2/.venv`
- 依赖：`nonebot2[httpx]`（2.5.0）、`nonebot-adapter-telegram`（0.1.0b21）
- 运行方式：FastAPI + httpx 混合驱动（`DRIVER=~fastapi+~httpx`）+ Telegram 长轮询（long polling）。
  - Telegram 侧仍为长轮询；FastAPI 仅监听 `127.0.0.1:8080`，供 AstrBot 桥接插件调用
  - 对外经 nginx 暴露 `https://<你的域名>:8443/astrbot_bridge/`（Cloudflare 代理，仅此路径）
- 机器人：[@irohaiku_bot](https://t.me/irohaiku_bot)
- systemd 服务名：`nonebot2`

## 内置命令

- `/start`：使用说明
- `/danbooru`、`/cosbooru`、`/setu`、`/cos`：见下文（Telegram 命令菜单展示 `/start`、`/danbooru`、`/cosbooru`、`/setu`、`/cos`、`/jk`、`/ip`、`/imgsearch`）
- 隐藏命令（不在命令菜单和帮助中展示，直接输入仍可用）：`/help`、`/ping`（查看服务器运行状态，IP 已脱敏）、`/echo <文本>`、`/saoji`
- `/danbooru`：从 Danbooru 随机获取一张图片并发送
  - 默认标签：`1girl rating:safe`
  - `/danbooru <数量>`：一次发送多张（分开发，每张单独一条消息），如 `/danbooru 3`；单次 1~10 张，API 调用间隔至少 1 秒，下载校验成功才写入去重记录
  - `/danbooru <数量> <标签...>`：多张 + 自定义标签，如 `/danbooru 3 cat_ears`
  - `/danbooru <标签...>`：自定义标签（空格分隔），未写 `rating:` 时自动追加 `rating:safe`；例如 `/danbooru cat_ears blue_sky`、`/danbooru 1girl rating:explicit`
  - 消息内容：图片地址（帖子页）、画师标签、原图地址（Source）、原图直链
  - Source 若为 Pixiv 原图直链（`i.pximg.net` / `i.pixiv.re` 的 `.../<pid>_pN.jpg/png`）或旧版 `member_illust.php?illust_id=<pid>`，会自动转为 `https://www.pixiv.net/artworks/<pid>`；其它站点链接保持原样
  - 去重：已获取的帖子 ID 记录在 `data/danbooru_seen.json`（最多保留最近 20000 条），“随机”抽到已记录的会自动重抽
  - 不留缓存：图片通过 curl 下载到内存后直接上传 Telegram 后丢弃，不写入磁盘
  - 视频/动图类帖子会自动跳过，重新抽取静态图片
  - 黑名单 tag：`yaoi`、`scat`、`guro`、`furry`；随机到带这些 tag 的帖子会跳过并重新抽取（`/posts/random.json` 不接受超过 2 个搜索 tag，因此为本地过滤）
  - rating 为 Questionable（q）或 Explicit（e）的图片会自动加 Telegram spoiler 遮罩

- `/cosbooru`：从 [Cosbooru](https://cos.lycore.co) 随机获取一张图片并发送（功能同 `/danbooru`，但说明中不含 Source）
  - 默认标签：`1girl rating:safe`
  - `/cosbooru <数量>`：一次发送多张（分开发，每张单独一条消息），如 `/cosbooru 3`；单次 1~10 张，API 调用间隔至少 1 秒，下载校验成功才写入去重记录
  - `/cosbooru <数量> <标签...>`、`/cosbooru <标签...>`：自定义标签（空格分隔，未写 `rating:` 时自动追加 `rating:safe`）
  - 消息内容：图片地址（`https://cos.lycore.co/posts/<id>`）、画师标签、原图直链；**不显示 Source**
  - 接口：Danbooru 兼容的 `/posts/random.json?tags=...`，无需登录；通过 curl 子进程访问
  - 去重：已获取的帖子 ID 记录在 `data/cosbooru_seen.json`（最多保留最近 20000 条，与 `/danbooru` 的记录分开），抽到已记录的会自动重抽
  - 黑名单 tag 同 `/danbooru`（`yaoi`、`scat`、`guro`、`furry`），本地跳过并重抽；只发静态图片，跳过视频/动图
  - rating 为 Questionable（q）或 Explicit（e）的图片会自动加 Telegram spoiler 遮罩

## danbooru 插件的实现说明

Danbooru 位于 Cloudflare 之后，会拦截“Chrome UA + 非浏览器 TLS 指纹”的请求（httpx / requests 直接收到 403 “Just a moment”），但会放行使用自报 UA 的 `curl`。因此插件通过 `curl` 子进程访问 `https://danbooru.donmai.us/posts/random.json?tags=...`，图片同理从 `cdn.donmai.us` 下载。不要在 `USER_AGENT` 里伪装浏览器 UA。

可选地在 `.env` 配置 Danbooru 账号（匿名目前可用，登录后可提高速率限制）：

```dotenv
DANBOORU_LOGIN=你的用户名
DANBOORU_API_KEY=你的APIKey
```

- `/setu`：从 [Lolicon API v2](https://api.lolicon.app/setu/v2) 随机获取一张 Pixiv 图片并发送（一条消息）
  - 默认：`r18=0`（非 R18）、`aiType=1`（非 AI 作品）
  - `/setu r18 [标签...]`：加上 `r18` 参数即获取 R18 作品（等价于 `r18=1`）
  - `/setu <数量> [r18] [标签...]`：可选的前置数量（1~9），如 `/setu 5`、`/setu 5 r18`（逐张发送）
  - 消息内容：图片 + PID（跳转 `https://www.pixiv.net/artworks/<PID>`）+ 作者 UID（跳转 `https://www.pixiv.net/users/<UID>`）+ `#tag` 列表（空格分隔）
  - `/setu <标签...>`：按标签筛选（最多 3 个条件，AND；单个条件内可用 `|` 表示 OR），如 `/setu ブルーアーカイブ`
  - `/setu r18=1` / `/setu aiType=2`：也可显式覆盖默认值（r18 取 0/1/2 或 false/true；aiType 取 0/1/2，0 未知、1 非 AI、2 AI），例如 `/setu r18=1 aiType=2 <标签...>`
  - 实现说明：Lolicon API 请求参数没有 `aiType` 过滤项（`aiType` 只是响应字段），插件默认发送 `excludeAI=true` 并在本地严格筛选 `aiType==1`，未命中自动重试；优先取 `regular` 规格图（原图可能超过 Telegram 限制），发送失败降级为文档发送；图片只在内存中，不落盘
  - 图片下载优先把 Lolicon 返回的 `i.pixiv.re` 地址换成 `i.pximg.net` 直连（带 `Referer: https://www.pixiv.net/`，实测 0.1~0.5 秒），失败再回退 `i.pixiv.nl` / `i.pixiv.re` / `i.pixiv.cat` 镜像（`i.pixiv.cat` 实测常返回 HTTP 500）；镜像冷缓存时常需 20 秒以上
  - 说明：`/setu` 未做跨请求去重（与 `/danbooru` 不同）；如需避免重复可后续加记录
  - R18 图片会加 Telegram spoiler 遮罩

- `/cos`：随机获取一张 cosplay 图片并发送（只发图片，无文字），**六来源均分权重（各 1/6）**：
  - `/cos <数量>`：可选的前置数量（1~9），如 `/cos 9`；多张时合并为一条相册发送；部分失败时附文字汇总；AstrBot 桥接调用忽略数量参数，始终只返回一张；相册发送前会自动修正超过 Telegram 图片尺寸限制的图片（缩放/补边，无法修正的以文档发送）
  - **JKAPI 半次元 cosplay**：[bcy_cos](https://jkapi.com/doc/bcy_cos.html)，返回 JSON 的 `content` 图片地址；优先请求 `https://d-hk-01.aaapi.top/api/bcy_cos`（该域名当前对该接口返回 404），失败回退主域名 `https://jkapi.com/api/bcy_cos`；参数名为 `apiKey`
  - **pandadiu.com**：抓取 COS 聚合分类（30 = 正片 31 + 场照 75）列表页随机页 → 随机帖子 → 帖子正文 `.con` 内随机图片；按站点建议限制抓取间隔≥1 秒；使用浏览器 UA + 3 次重试（跨境线路偶发超时）
  - **cosz.com**：通过 WordPress REST API（`/wp-json/wp/v2/posts?categories=3`，Cosplay 分类）取随机页 → 随机帖子 → 正文 `.rendered` 内的图片（过滤 `/thumb/`）；浏览器 UA + 3 次重试，抓取间隔≥1 秒
  - **a2cy.com**：抓取 `/acg/cos/` 分类列表（`index_N.html` 随机页）→ 随机文章（`/acg/cos/cosplay/...` 或 `/phone/list/cos/...`）→ 正文图库（`imgBox` / `cy_cosCon`）内随机一张本站图（`/d/file/`）；站点 DNS 在部分网络会返回不可达 CDN 节点，Go 版抓取时优先直连实测可达的边缘 IP（保留 SNI 校验），失败再回退系统 DNS；抓取间隔≥1 秒
  - **pangcy.net（胖次元）**：WordPress REST API（`/wp-json/wp/v2/posts?per_page=20&page=N&_fields=id,link,content,categories&categories_exclude=124`，排除 124 手办分类）取随机页 → 随机文章 → 正文 `content.rendered` 内随机图片（宿主 `pangcy.net` / `imgpanpan.vip` 且路径含 `/wp-content/uploads/`）；接口响应前带 PHP Warning HTML，解析时从第一个 `[` 起截取 JSON；抓取间隔≥1 秒
  - **yituyu.com（艺图语，tag 46 Cosplay）**：抓取 `/tag/46/` 列表（`/tag/46/pN/` 随机页，总页数首次探测后缓存 6 小时）→ 随机相册 `/gallery/<id>/` → 相册内初始加载的图库图片（`gallerypic` 内 `data-img` / `data-src`）→ 随机一张；图片 CDN 会校验 Referer（使用 `https://www.yituyu.com/gallery/`）且 DNS 轮询的部分 IP 在当前网络不可达，Go 版下载时按随机顺序逐个 IP 以短连接超时尝试（不并发连接同一站点，避免 CDN 限流）；抓取间隔≥1 秒
  - 并发获取：按权重选择首选，约 1.5、4、8 秒分阶段启动备份，之后每 4 秒补一个，失败提前补位；首个备份成功即取消其余备份。首选失败或超过预算（JKAPI 42 秒，其它 25 秒）才取备份；单张总预算 50 秒。下载 404 或无效图片时重抽，同一来源最多 3 次。yituyu 图片跨命令串行，优先尝试 10 分钟内成功且 DNS 仍返回的 IP，每个 IP 最多 6 秒（含正文），总预算 20 秒。
  - 图片在内存中下载并上传，不落盘；发送失败时自动降级为文档发送

- `/jk`：随机抓取一张 JK 图片发送（只发图片），**三来源均分权重（各 1/3）**：
  - `/jk <数量>`：可选的前置数量（1~9），如 `/jk 9`；多张时合并为一条相册发送；部分失败时附文字汇总；AstrBot 桥接调用忽略数量参数，始终只返回一张；相册发送前同样会修正超限图片
  - **cosz.com/jk**：WP REST API `/wp-json/wp/v2/posts?categories=4`（JK 分类 id=4）
  - **jk.rs**：WP REST API `/wp-json/wp/v2/posts?categories_exclude=2`（全站，排除 Anime 分类 id=2）
  - **yituyu.com（艺图语，tag 424 JK）**：同 `/cos` 的 yituyu 抓取逻辑，列表为 `/tag/424/`；相册初始图片随机一张，下载带 Referer 并支持多 IP 尝试
  - 两次请求用相同 `per_page=20`，读取 `X-WP-TotalPages` 随机页 → 随机帖子 → 正文随机图（过滤缩略图/主题资源）
  - 与 `/cos` 相同的并发备份 + 404 重抽逻辑；浏览器 UA + 抓取间隔 ≥ 1 秒；图片仅内存处理，不落盘

- `/saoji`（隐藏命令，不在菜单和帮助中展示）：随机发送一张图片（图片始终带 Telegram spoiler 遮罩），**五来源均分权重（各 20%）**：
  - `/saoji <数量>`：可选的前置数量（1~9），如 `/saoji 5`；多张时合成一条相册（media group）发送，图片仍带 spoiler
  - **CoserLab**：通过 `coserlab.io` 的 WordPress REST API（`/wp-json/wp/v2/posts?per_page=20&_fields=id,link,content`）取随机页 → 随机文章 → 正文 `content.rendered` 内随机图片（`src` / `data-src`，限 `nian.nz` / `coserlab.io` 宿主且路径含 `/wp-content/`）
  - **MissKON**：通过 `misskon.com` 的 WordPress REST API（`/wp-json/wp/v2/posts?per_page=20&_fields=id,link,content`）取随机页 → 随机文章 → 正文 `content.rendered` 内随机图片（`data-src` / `src`，宿主支持 misskon.com / mrcong.com / bp.blogspot.com）
  - **Girl Atlas**：抓取 `www.girl-atlas.com/daily-updates` 的相册列表 → 随机相册 → 页内随机一张大图（`!lrg`）
  - **Danryoku**：抓取 `danryoku.com` 的 `cosplay` / `japan` / `china` / `korea` / `taiwan` 分类 → 随机分类 → 随机页 → 随机文章 → 正文 `id="post-content"` 内随机图片（`data-lazy-src`）
  - **GalleryEpic**：抓取 `galleryepic.com/zh/cosplays/1` 图集列表（分页 `/zh/cosplays/N`，`/zh/cosplays/` 本身会 404）→ 随机列表页 → 随机图集 `/zh/cosplay/<id>` → 解析页面内嵌 JSON 的 `images` UUID 数组（全部图片；失败时回退 `<img>` 标签）→ 随机一张 `https://static.galleryepic.xyz/image/<uuid>`；图集图片为 WebP 或 AVIF，Telegram 前端对单张 WebP 直接发送、相册内 WebP 转 JPEG，AVIF 一律转 JPEG（纯 Go 解码）
  - 与 `/cos` 相同的并发备份 + 404 重抽逻辑；浏览器 UA + 抓取间隔 ≥ 1 秒；图片仅内存处理，不落盘

- `/ip <ipaddr>`：调用 [ip-api.com](http://ip-api.com) 查询 IP 信息（一条文本消息）
  - 输出：IP、国家/地区、省/州、城市、邮编、时区、ISP、组织、ASN、反向 DNS、经纬度，以及代理/移动网络/数据中心标记
  - 先用 Python `ipaddress` 校验 IPv4/IPv6；非法输入返回用法提示；私有/保留地址会提示无法查询
  - 免费接口仅支持 HTTP（HTTPS 会 403）；内置约 1.4 秒最小请求间隔与 10 分钟内存缓存（上限 128 条）

- `/imgsearch`（别名 `/搜图`）：多平台以图搜图（参考 koishi-plugin-image-search）
  - 三种触发方式：图片说明写 `/imgsearch` 并直接发图；回复一张图片发送 `/imgsearch`；先发 `/imgsearch` 再在 120 秒内发图
  - 并行查询 4 个平台，每个平台取相似度最高的一条结果：
    - **SauceNAO**：官方 API（JSON，`output_type=2`、`db=999`、`numres=10`，API Key 已内置），遍历全部结果取最高相似度，**< 60% 不显示**
    - **IQDB**：iqdb.org 上传搜索并解析 HTML，取最高相似度，**< 60% 不显示**
    - **ascii2d**：ascii2d.net 上传搜索（色合检索 + 特征检索），无相似度数值，显示最相似一条（当前该站对 VPS 有 Cloudflare 拦截，会在结果末尾注明失败）
    - **AnimeTrace**：api.animetrace.com 新 API（模型列表动态获取），无相似度数值，`not_confident=True` 的低置信结果不显示
  - 所有平台都无结果/低于阈值时回复“没有找到相似度 ≥60% 的结果”；失败平台会附在末尾说明
  - 图片通过 `bot.get_file` 下载到内存（不落盘），上限 10 MB；SauceNAO 免费 key 全局节流 7.5 秒

## AstrBot 桥接（nonebot_plugin_astrbot_bridge）

让 AstrBot（QQ 官方机器人）把 `/danbooru`、`/cosbooru`、`/ip`、`/jk`、`/cos` 转发到本 NoneBot 执行并把结果发回 QQ 会话。

- 本机安装：`/opt/nonebot2/plugins/nonebot_plugin_astrbot_bridge/`（来自用户提供的 `nonebot_plugin_astrbot_bridge-v0.2.0.zip`）
- 接口：`POST /astrbot_bridge/invoke`（Bearer Token 鉴权）、`GET /astrbot_bridge/health`
- 公开地址：`https://<你的域名>:8443/astrbot_bridge/invoke`（nginx 8443 → 127.0.0.1:8080；Cloudflare 代理端口 8443）
- `.env` 相关配置：

```dotenv
DRIVER=~fastapi+~httpx
HOST=127.0.0.1
PORT=8080
ASTRBOT_BRIDGE_TOKEN=<与 AstrBot 侧 config 的 token 一致>
ASTRBOT_BRIDGE_USER_ID=<你的 Telegram 用户 ID>
ASTRBOT_BRIDGE_CHAT_TYPE=private
ASTRBOT_BRIDGE_ALLOWED_COMMANDS=["danbooru", "cosbooru", "ip", "jk", "cos"]
ASTRBOT_BRIDGE_TIMEOUT_SECONDS=85
ASTRBOT_BRIDGE_MAX_IMAGE_BYTES=10485760
ASTRBOT_BRIDGE_MAX_IMAGES=10
```

- 合成事件只用于 `/danbooru`、`/cosbooru`、`/ip`、`/jk`、`/cos`，不会真的向 Telegram 发消息（发送 API 被拦截并回传）
- `/ip` 在桥接上下文（检测到 `astrbot_bridge.capture.current_capture` 活跃）时由 Pillow + NotoSansCJK 渲染成 PNG 图片回传；Telegram 直接发 `/ip` 仍为文本
- `/danbooru`、`/cosbooru` 回传图片 + 说明文字（AstrBot 默认分开发送；如需合并可配置 AstrBot 侧 `merge_image_commands`）
- `/jk`、`/cos` 桥接调用时忽略数量参数，始终只回传一张图片（Telegram 侧才支持 `/cos <数量>`、`/jk <数量>`）
- 需要 Pillow 与中文字体：`.venv` 内 `Pillow==13.0.0`，系统已装 `fonts-noto-cjk`
- AstrBot 侧部署与配置见工作区 `astrbot-bridge/README.md`

## 常用操作

```bash
systemctl status nonebot2          # 查看状态
journalctl -u nonebot2 -f          # 实时日志
systemctl restart nonebot2         # 修改配置/插件后重启
systemctl stop nonebot2            # 停止
systemctl disable --now nonebot2   # 停止并取消开机自启
```

## 目录结构

```
/opt/nonebot2/
├── .env                 # 配置（token 在这里，权限 600）
├── bot.py               # 入口：初始化、注册 Telegram 适配器、加载 plugins/
├── plugins/
│   ├── basic.py         # 示例命令：/start /help /ping /echo
│   ├── danbooru.py      # Danbooru 随机图插件
│   ├── setu.py          # Lolicon 随机图插件
│   ├── cos.py           # 六来源 cosplay 随机图插件
│   ├── jk.py            # JK 随机图插件（cosz + jk.rs + yituyu）
│   ├── saoji.py         # CoserLab / MissKON / Girl Atlas / Danryoku / GalleryEpic 随机图插件（隐藏命令 /saoji）
│   ├── ipinfo.py        # /ip IP 信息查询插件
│   ├── imgsearch.py     # /imgsearch 多平台以图搜图插件
│   └── nonebot_plugin_astrbot_bridge/   # AstrBot 桥接（远端执行+回传）
├── data/
│   └── danbooru_seen.json   # 已获取图片的帖子 ID（去重记录，非图片缓存）
└── .venv/               # 虚拟环境
```

## 添加插件

把插件文件放进 `/opt/nonebot2/plugins/`（每个 `.py` 一个插件，或带 `__init__.py` 的目录），然后：

```bash
systemctl restart nonebot2
journalctl -u nonebot2 -n 50
```

新插件若依赖第三方库：

```bash
/opt/nonebot2/.venv/bin/pip install <包名>
systemctl restart nonebot2
```

## 配置说明（.env）

```dotenv
ENVIRONMENT=prod
DRIVER=~fastapi+~httpx
HOST=127.0.0.1
PORT=8080
LOG_LEVEL=INFO
SUPERUSERS=[]
COMMAND_START=["/"]
TELEGRAM_BOTS=[{"token":"<BOT_TOKEN>","api_server":"https://api.telegram.org/","is_webhook":false}]
```

- `TELEGRAM_BOTS` 是 JSON 数组，每项一个机器人；`is_webhook=false` 即长轮询
- 若需走代理：在 `.env` 加 `TELEGRAM_PROXY=http://127.0.0.1:7890`
- 已改为 FastAPI + httpx 混合驱动以承载 AstrBot 桥接路由；Telegram 适配器仍用 httpx 客户端，长轮询不受影响
- `/cos` 的 JKAPI 来源需要 `JKAPI_KEY`；`/imgsearch` 的 SauceNAO 需要 `SAUCENAO_API_KEY`

```dotenv
JKAPI_KEY=<你的 JKAPI Key>
SAUCENAO_API_KEY=<你的 SauceNAO API Key>
```

- 这两个 Key 也可以挂在进程环境变量里（插件用 `get_plugin_config` 读取）；不配置时对应来源会返回“未配置”错误，其它功能不受影响

## 资源

- 服务内存上限：`MemoryHigh=200M` / `MemoryMax=300M`（unit 文件内）
- 主机已新增 512M swapfile（`/swapfile`，写入 `/etc/fstab`）

## 仓库结构

- `bot.py`、`nonebot2.service`：入口与 systemd unit（对应服务器 `/opt/nonebot2/`）
- `plugins/`：各命令插件与 AstrBot 桥接插件
- `.env.example`：配置模板；复制为 `.env` 并填入 token / API Key 后使用

> 请勿把真实的 `.env`、`conn.json`、Bot Token、SauceNAO / JKAPI Key 提交到仓库。

## Go 版说明（golang 分支）

- 入口：`cmd/irohaiku-bot`；部署：`/opt/irohaiku-tg/irohaiku-bot` + `.env` + `data/`（`danbooru_seen.json` 与旧版相同路径）。
- systemd unit：`irohaiku-tg.service`（`GOMEMLIMIT=128MiB`、`MemoryHigh=128M`、`MemoryMax=192M`）。
- Alpine（OpenRC）部署：`apk add nginx curl font-noto-cjk`；`alpine/irohaiku-tg.init` → `/etc/init.d/irohaiku-tg`（supervise-daemon 自动重启，日志 `/var/log/irohaiku-tg.log`）、`alpine/run.sh` → `/opt/irohaiku-tg/run.sh`（`GOMEMLIMIT=128MiB`）、`alpine/9-1-bridge.conf` → `/etc/nginx/http.d/9-1-bridge.conf`；`rc-update add nginx default && rc-update add irohaiku-tg default`。`font-noto-cjk` 是桥接 `/ip` 渲染 PNG 必需的。
- 公网入口（仅 IPv6 的机器）：Cloudflare 橙云 + `9-1.basmc.org` 的 AAAA 记录指向 IPv6 源站，回源 `:8443` → nginx（证书 `/etc/ssl/acme/basmc.{crt,key}`，`*.basmc.org`）→ `127.0.0.1:8080`。这样 IPv4 客户端（含 AstrBot）可正常访问，入口 URL 不变。
- `internal/commands` 返回结构化 `Result`（文本 / 图片），Telegram 前端与桥接前端共用同一套命令逻辑：
  - Telegram 用 `gopkg.in/telebot.v4`，HTTP 超时 90 秒。`/saoji` 始终 `HasSpoiler`，`/setu` R18 与两个 Booru 的 rating `q`/`e` 加 spoiler；剧透静图失败压缩重试一次，仍失败或剧透 GIF 失败只发提示，普通图片才回退为文档。命令菜单只注册 `/start /danbooru /cosbooru /setu /cos /jk /ip /imgsearch`。
  - `/imgsearch` 的三种触发方式（图片说明、回复图片、120 秒内发图）由 `internal/telegram` + `internal/commands/imgsearch.go` 处理。
- AstrBot 桥接协议不变（`POST /astrbot_bridge/invoke`、`GET /astrbot_bridge/health`，端口 8080，Bearer Token / 命令白名单 / 错误码 / base64 图片与旧插件一致）；桥接调用 `/ip` 时用 `golang.org/x/image` + NotoSansCJK 渲染 PNG（字体缺失时降级文本）。
- `/danbooru` 仍用 `curl` 子进程绕过 Cloudflare；`/setu` 优先直连 `i.pximg.net`（Referer `https://www.pixiv.net/`），失败回退 `i.pixiv.nl` / `i.pixiv.re` / `i.pixiv.cat` 镜像。
- 测试：`go test ./...`（解析器、桥接格式、命令解析、权重等单测）。
