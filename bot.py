import nonebot
from nonebot.adapters.telegram import Adapter as TelegramAdapter

nonebot.init()

driver = nonebot.get_driver()
driver.register_adapter(TelegramAdapter)

# 自动加载 plugins/ 目录下的插件
nonebot.load_plugins("plugins")

if __name__ == "__main__":
    nonebot.run()
