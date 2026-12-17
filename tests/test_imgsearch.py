"""在 VPS 上实测 imgsearch 插件核心逻辑（不经过 Telegram）。"""
import asyncio
import sys
from types import SimpleNamespace

sys.path.insert(0, "/opt/nonebot2")

import nonebot  # noqa: E402

nonebot.init()
nonebot.load_plugins("/opt/nonebot2/plugins")
plugin = nonebot.get_plugin("imgsearch")
assert plugin is not None, "imgsearch 插件未加载"
m = plugin.module

# ---- IQDB 解析（用之前保存的真实结果页） ----
html = open("/tmp/iqdb.html", encoding="utf-8", errors="replace").read()
iqdb_results = m.parse_iqdb(html)
print("IQDB parsed:", iqdb_results[:4])
assert iqdb_results, "IQDB 解析为空"
sim, url = max(iqdb_results, key=lambda x: x[0])
assert sim == 99.0 and "sankakucomplex.com/post/show/154133" in url
print("IQDB parse OK:", sim, url)

# ---- ascii2d 解析（合成 HTML，按 Koishi 的结构） ----
fake_ascii = (
    '<div class="item-box"><div class="image-box"><img src="/x"></div></div>'
    '<div class="item-box"><div class="image-box"><img src="/y"></div>'
    '<div class="detail-box"><div class="detail-box-info">'
    '<h6><a href="https://www.pixiv.net/artworks/111" target="_blank">Title</a></h6>'
    "</div></div></div>"
)
assert m.parse_ascii2d(fake_ascii) == "https://www.pixiv.net/artworks/111"
assert m.parse_ascii2d("<html>nothing</html>") is None
print("ascii2d parse OK")

# ---- AnimeTrace 结果筛选 ----
fake_at = {
    "code": 0,
    "data": [
        {"not_confident": True, "character": [{"character": "低置信", "work": "X"}]},
        {"not_confident": False, "character": [{"character": "高置信角色", "work": "高置信作品"}]},
    ],
}
assert m.pick_animetrace(fake_at) == ("高置信角色", "高置信作品")
assert m.pick_animetrace({"code": 0, "data": [{"not_confident": True, "character": [{"character": "a", "work": "b"}]}]}) is None
print("animetrace filter OK")

# ---- 图片提取 ----
from nonebot.adapters.telegram import Message  # noqa: E402
from nonebot.adapters.telegram.model import Message as ModelMessage  # noqa: E402

pm = ModelMessage.model_validate(
    {
        "message_id": 1,
        "date": 1700000000,
        "chat": {"id": 123, "type": "private"},
        "from": {"id": 456, "is_bot": False, "first_name": "T"},
        "photo": [
            {"file_id": "small", "file_unique_id": "u1", "width": 100, "height": 100},
            {"file_id": "big", "file_unique_id": "u2", "width": 800, "height": 600},
        ],
        "caption": "/imgsearch",
    }
)
msg = Message.model_validate(pm.model_dump(by_alias=True, exclude_none=True))
ev = SimpleNamespace(get_message=lambda: msg, reply_to_message=None)
assert m.extract_image_file_id(ev) == "big"
reply_ev = SimpleNamespace(
    get_message=lambda: Message(),
    reply_to_message=SimpleNamespace(photo=[SimpleNamespace(file_id="rbig")], document=None, animation=None, sticker=None),
)
assert m.extract_image_file_id(reply_ev) == "rbig"
print("extract_image_file_id OK")


async def main():
    data = open("/tmp/testimg.jpg", "rb").read()
    text = await m.search_all("testimg.jpg", data)
    print("===== search_all result =====")
    print(text)
    print("=============================")
    assert "SauceNAO（92.51%）" in text
    assert "https://danbooru.donmai.us/post/show/307140" in text
    assert "IQDB（99%）" in text
    assert "ascii2d" in text  # Cloudflare 失败说明会出现
    print("ALL OK")


asyncio.run(main())
