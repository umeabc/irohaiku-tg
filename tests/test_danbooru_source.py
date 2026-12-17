"""在 VPS 上验证 /danbooru 的 Source 链接归一化。"""
import sys

sys.path.insert(0, "/opt/nonebot2")

import nonebot  # noqa: E402

nonebot.init()
nonebot.load_plugins("/opt/nonebot2/plugins")
plugin = nonebot.get_plugin("danbooru")
assert plugin is not None
m = plugin.module

cases = {
    "https://i.pximg.net/img-original/img/2025/11/09/21/46/18/137287454_p0.jpg": "https://www.pixiv.net/artworks/137287454",
    "https://i.pximg.net/img-master/img/2024/09/27/14/22/00/122810835_p0_master1200.jpg": "https://www.pixiv.net/artworks/122810835",
    "https://i.pximg.net/c/540x540_70/img-master/img/2021/06/14/17/25/59/90551655_p0_master1200.jpg": "https://www.pixiv.net/artworks/90551655",
    "https://i.pximg.net/img-original/img/2020/01/01/00/00/00/123456_p2.png?foo=bar": "https://www.pixiv.net/artworks/123456",
    "https://i.pixiv.re/img-original/img/2024/09/27/14/22/00/122810835_p0.jpg": "https://www.pixiv.net/artworks/122810835",
    "https://www.pixiv.net/member_illust.php?mode=medium&illust_id=1535278": "https://www.pixiv.net/artworks/1535278",
    "https://www.pixiv.net/en/artworks/12345": "https://www.pixiv.net/artworks/12345",
    "https://x.com/varon666/status/2132468148292980797": "https://x.com/varon666/status/2132468148292980797",
    "http://i2.pixiv.net/img30/img/c_kashi1010/39641747.jpg": "http://i2.pixiv.net/img30/img/c_kashi1010/39641747.jpg",
    "": "",
}
for src, expect in cases.items():
    got = m.normalize_source(src)
    assert got == expect, f"{src!r} -> {got!r} != {expect!r}"
    print("OK", src[:70], "->", got)

caption = m.build_caption(
    {
        "id": 1,
        "tag_string_artist": "someone",
        "source": "https://i.pximg.net/img-original/img/2025/11/09/21/46/18/137287454_p0.png",
        "file_url": "https://cdn.donmai.us/original/x.png",
    }
)
print("--- caption ---")
print(caption)
assert "原图地址（Source）：https://www.pixiv.net/artworks/137287454" in caption
print("ALL OK")
