"""在 VPS 上实测 setu 插件的核心逻辑（不经过 Telegram）。"""
import asyncio
import re
import sys

sys.path.insert(0, "/opt/nonebot2")

import nonebot  # noqa: E402

nonebot.init()
nonebot.load_plugins("/opt/nonebot2/plugins")
plugin = nonebot.get_plugin("setu")
assert plugin is not None, "setu 插件未加载"
m = plugin.module

# ---- 参数解析 ----
assert m.parse_args("") == (0, 1, [])
assert m.parse_args("r18=1") == (1, 1, [])
assert m.parse_args("r18=false aiType=2 blue_archive") == (0, 2, ["blue_archive"])
assert m.parse_args("aitype=0 tagA|tagB") == (0, 0, ["tagA|tagB"])
assert m.parse_args("@irohaiku_bot 2") == (0, 1, ["2"])
for bad in ("r18=3", "aiType=9", "a b c d", "r18=x"):
    try:
        m.parse_args(bad)
        raise AssertionError(f"应报错: {bad}")
    except ValueError as e:
        print("reject ok:", bad, "->", e)
print("parse_args OK")

# ---- caption 截断 ----
fake = {
    "pid": 123,
    "uid": 456,
    "tags": ["a" * 60, "b" * 60, "c" * 60, "tag<&>"],
}
cap = m.build_caption(fake)
assert len(cap) <= 1024
assert 'href="https://www.pixiv.net/artworks/123"' in cap
assert 'href="https://www.pixiv.net/users/456"' in cap
assert cap.rstrip().splitlines()[-1].endswith("…") or "…" not in cap
print("caption truncation len:", len(cap))
long_fake = {"pid": 1, "uid": 2, "tags": [f"t{i}" for i in range(500)]}
assert len(m.build_caption(long_fake)) <= 1024
assert m.build_caption({"pid": 1, "uid": 2, "tags": []}) == (
    'PID: <a href="https://www.pixiv.net/artworks/1">1</a>\n'
    '作者 UID: <a href="https://www.pixiv.net/users/2">2</a>'
)
print("caption OK")


async def main():
    # 默认条件：r18=0、aiType=1
    post = await m.fetch_post(0, 1, [])
    print(
        "default:", post["pid"], "aiType", post["aiType"], "r18", post["r18"],
        "tags", len(post.get("tags", [])), "keys", list(post["urls"].keys()),
    )
    assert post["aiType"] == 1 and post["r18"] is False

    caption = m.build_caption(post)
    assert len(caption) <= 1024
    assert "https://www.pixiv.net/artworks/%s" % post["pid"] in caption
    assert "https://www.pixiv.net/users/%s" % post["uid"] in caption
    assert re.search(r"#[^\s#]+", caption) or not post.get("tags")
    print("caption:", caption[:200].replace("\n", " | "))
    print("caption total len:", len(caption))

    filename, data = await m.download_image(post)
    print("image:", filename, len(data), "head", data[:4].hex())
    assert len(data) > 1024 and filename.endswith((".jpg", ".jpeg", ".png", ".webp"))
    assert data[:3] == b"\xff\xd8\xff" or data[:8] == b"\x89PNG\r\n\x1a\n"

    # 标签筛选（中文标签）
    post2 = await m.fetch_post(0, 1, ["ブルーアーカイブ"])
    print("tagged:", post2["pid"], "aiType", post2["aiType"], "r18", post2["r18"], post2.get("tags", [])[:3])
    assert post2["aiType"] == 1 and post2["r18"] is False
    print("ALL OK")


asyncio.run(main())
