"""在 VPS 上实测 danbooru 插件的核心逻辑（不经过 Telegram）。"""
import asyncio
import sys
from pathlib import Path

sys.path.insert(0, "/opt/nonebot2")

import nonebot  # noqa: E402

nonebot.init()
nonebot.load_plugins("/opt/nonebot2/plugins")

plugin = nonebot.get_plugin("danbooru")
assert plugin is not None, "插件未加载"
d = plugin.module

# ---- 参数解析 ----
cases = [
    ("", (1, ["1girl", "rating:safe"])),
    ("3", (3, ["1girl", "rating:safe"])),
    ("2 cat_ears", (2, ["cat_ears", "rating:safe"])),
    ("@irohaiku_bot 3 blue_sky", (3, ["blue_sky", "rating:safe"])),
    ("cat_ears rating:explicit", (1, ["cat_ears", "rating:explicit"])),
    ("1girl", (1, ["1girl", "rating:safe"])),
]
for text, expect in cases:
    got = d.parse_args(text)
    assert got == expect, f"parse_args({text!r}) = {got}, expect {expect}"
try:
    d.parse_args("11")
    raise AssertionError("11 张应报错")
except ValueError as e:
    print("limit check ok:", e)
print("parse_args OK")

# 用临时文件测试去重记录，避免污染正式数据
d.SEEN_FILE = Path("/tmp/test_dan_seen.json")
d._seen_loaded = False
d._seen_list.clear()
d._seen_set.clear()
try:
    d.SEEN_FILE.unlink()
except FileNotFoundError:
    pass


async def main():
    ids = []
    for i in range(3):
        post = await d.pick_post(["1girl", "rating:safe"])
        ids.append(post["id"])
        name, data = await d.download_image(post)
        print(f"[{i}] id={post['id']} ext={post.get('file_ext')} rating={post.get('rating')} bytes={len(data)} name={name}")
    assert len(set(ids)) == 3, f"随机结果重复: {ids}"
    print("seen file:", d.SEEN_FILE.read_text())
    print("ALL OK")


asyncio.run(main())
