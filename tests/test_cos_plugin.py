"""在 VPS 上实测 cos 插件核心逻辑（不经过 Telegram）。"""
import asyncio
import sys

sys.path.insert(0, "/opt/nonebot2")

import httpx  # noqa: E402
import nonebot  # noqa: E402

nonebot.init()
nonebot.load_plugins("/opt/nonebot2/plugins")
plugin = nonebot.get_plugin("cos")
assert plugin is not None, "cos 插件未加载"
m = plugin.module


async def main():
    headers = {"User-Agent": m.USER_AGENT, "Accept": "application/json"}
    async with httpx.AsyncClient(
        timeout=httpx.Timeout(25.0, connect=10.0),
        headers=headers,
        follow_redirects=True,
    ) as client:
        url = await m.fetch_image_url(client)
    print("image url:", url)
    assert url.startswith(("http://", "https://"))

    filename, data = await m.download_image(url)
    print("downloaded:", filename, len(data), "head:", data[:4].hex())
    assert len(data) > 1024
    assert filename.endswith((".jpg", ".jpeg", ".png", ".webp", ".gif"))
    assert data[:3] == b"\xff\xd8\xff" or data[:8] == b"\x89PNG\r\n\x1a\n"

    # 连取 3 张，确认稳定
    for i in range(3):
        async with httpx.AsyncClient(
            timeout=httpx.Timeout(25.0, connect=10.0),
            headers=headers,
            follow_redirects=True,
        ) as client:
            u = await m.fetch_image_url(client)
        print(f"[{i}] {u}")
    print("ALL OK")


asyncio.run(main())
