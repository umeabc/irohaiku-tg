import sys, types, asyncio, importlib.util


def mod(name, **attrs):
    m = types.ModuleType(name)
    for k, v in attrs.items():
        setattr(m, k, v)
    sys.modules[name] = m
    return m


class _Matcher:
    def handle(self, *a, **k):
        def deco(f):
            return f

        return deco


class _Cfg:
    danbooru_login = None
    danbooru_api_key = None


mod("nonebot", on_command=lambda *a, **k: _Matcher(), get_driver=lambda: types.SimpleNamespace(on_bot_connect=lambda f: f), get_plugin_config=lambda cfg: _Cfg())
mod("nonebot.adapters")
mod("nonebot.adapters.telegram", Bot=object, Message=object)
mod("nonebot.adapters.telegram.event", MessageEvent=object)
mod("nonebot.adapters.telegram.exception", ActionFailed=Exception)
mod("nonebot.adapters.telegram.model", BotCommand=object)


class _BaseModel:
    def __init__(self, **kw):
        for k, v in kw.items():
            setattr(self, k, v)


mod("pydantic", BaseModel=_BaseModel)
mark = lambda *a, **k: print("[log]", *a)
mod("nonebot.log", logger=types.SimpleNamespace(debug=mark, error=mark, warning=mark, info=mark))
mod("nonebot.params", CommandArg=lambda: None)


def load(name):
    spec = importlib.util.spec_from_file_location(name, f"/tmp/{name}.py")
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


class FakeBot:
    def __init__(self):
        self.calls = []

    async def send_photo(self, **kw):
        self.calls.append(("photo", kw))
        return {"message_id": 1}

    async def send_document(self, **kw):
        self.calls.append(("document", kw))
        return {"message_id": 1}

    async def send(self, event, msg, **kw):
        self.calls.append(("text", msg))


class FakeChat:
    id = 100


class FakeEvent:
    chat = FakeChat()
    message_thread_id = None


async def main():
    dan = load("danbooru")
    bot = FakeBot()
    for rating in ("g", "s", "q", "e"):
        bot.calls.clear()
        await dan.send_image(
            bot,
            FakeEvent(),
            {"id": 1, "rating": rating, "tag_string_artist": "a", "source": "", "file_url": ""},
            "1.jpg",
            b"x" * 500,
        )
        print("danbooru rating", rating, "->", bot.calls[0][0], "has_spoiler=", bot.calls[0][1].get("has_spoiler"))

    setu = load("setu")
    for spoiler in (False, True):
        bot.calls.clear()
        await setu.send_image(bot, FakeEvent(), "s.jpg", b"x" * 500, "cap", spoiler)
        print("setu spoiler", spoiler, "->", bot.calls[0][0], "has_spoiler=", bot.calls[0][1].get("has_spoiler"))

    saoji = load("saoji")

    async def fake_fetch():
        return "https://img.pixibb.com/a.jpg"

    async def fake_download(url):
        return "a.jpg", b"x" * 500

    saoji.fetch_image_url = fake_fetch
    saoji.download_image = fake_download

    bot.calls.clear()
    await saoji.handle_saoji(bot, FakeEvent())
    print("saoji ->", bot.calls[0][0], "has_spoiler=", bot.calls[0][1].get("has_spoiler"))

    # 检查 saoji 的过滤逻辑样例
    print("check ai:", saoji.check_post({"ai-lookbook"}, {"aigirl"}))
    print("check anime:", saoji.check_post({"anime"}, set()))
    print("check nude:", saoji.check_post({"sexy-girls"}, {"nude"}))
    print("check normal:", saoji.check_post({"sexy-girls"}, {"sexy-girl"}))


asyncio.run(main())
