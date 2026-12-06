# Telegram Shell Bot（Go）

一个通过 Telegram 对话远程执行云服务器命令的机器人：

- 使用 Telegram Bot API 的 `getUpdates` 长轮询接收消息，`sendMessage` / `sendPhoto` 返回结果。
- 每个用户可创建多个**持久 Shell 会话**，会话之间状态隔离，会话内 `cd`、`export` 等状态会保留。
- 执行结果按字符数判断：短结果直接发文本；长结果渲染成深色终端风格的 PNG 图片发送（超长时自动分多张）。
- 支持新建、列出、切换、删除会话；支持白名单鉴权与敏感环境变量过滤。

## 1. 创建机器人并获取 ID

1. 在 Telegram 里找 [@BotFather](https://t.me/BotFather)，发送 `/newbot`，按提示创建并保存 **Bot Token**。
2. 找 [@userinfobot](https://t.me/userinfobot) 发送任意消息，获取你自己的 **User ID**（纯数字）。
3. 把 Token 和 User ID 填进环境变量（见下表）。未配置白名单时程序会拒绝启动，避免机器人被陌生人滥用。

## 2. 配置

复制 `.env.example` 并按实际情况修改，或直接 export：

| 环境变量                  | 必填 | 默认值                        | 说明                                      |
| --------------------- | -- | -------------------------- | --------------------------------------- |
| `TELEGRAM_BOT_TOKEN`  | 是  | -                          | BotFather 给的 Token                      |
| `ALLOWED_USER_IDS`    | 是  | -                          | 允许使用的用户 ID，多个用英文逗号分隔，例如 `123456,789000` |
| `WORKDIR`             | 否  | `/`                        | Shell 会话的初始工作目录                         |
| `SHELL_PATH`          | 否  | `/bin/bash`                | 使用的 Shell 路径                            |
| `POLL_TIMEOUT`        | 否  | `30`                       | getUpdates 长轮询超时（秒）                     |
| `COMMAND_TIMEOUT`     | 否  | `60`                       | 单条命令超时（秒），超时会终止对应会话                     |
| `MAX_TEXT_CHARS`      | 否  | `3500`                     | 超过该字符数就改用图片返回（Telegram 文本上限 4096）       |
| `MAX_SESSIONS`        | 否  | `8`                        | 每个用户最多同时存在的会话数                          |
| `MAX_LINES_PER_IMAGE` | 否  | `90`                       | 每张图片最多多少行，超出自动分页                        |
| `FONT_PATH`           | 否  | 自动探测                       | 自定义 TTF/TTC 字体路径                        |
| `TELEGRAM_API_BASE`   | 否  | `https://api.telegram.org` | 用于自建 API 代理/测试                          |
| `AUDIT_LOG_PATH`      | 否  | `logs/commands.log`        | 用户命令审计日志路径；相对路径基于工作目录，不写入 journald      |
| `AUDIT_KEEP_DAYS`     | 否  | `30`                       | 压缩归档保留天数，超期自动删除                         |

启动：

```bash
cd /opt/telegram-shell-bot
export TELEGRAM_BOT_TOKEN='123456:ABC...'
export ALLOWED_USER_IDS='123456789'
./telegram-shell-bot
```

或者从源码编译（需要 Go 1.21+）：

```bash
go build -o telegram-shell-bot .
go test ./...
```

## 3. 对话里的命令

| 命令                  | 作用                                             |
| ------------------- | ---------------------------------------------- |
| 任意文本                | 在当前会话执行命令，例如 `pwd`、`ls -la`、`cd /tmp && df -h` |
| `/new [名称]`         | 新建会话并自动切换过去                                    |
| `/sessions`         | 列出会话，`*` 表示当前会话                                |
| `/use <编号>`         | 切换到指定会话                                        |
| `/delete [编号\|all]` | 删除会话；不带参数删除当前会话                                |
| `/img <命令>`         | 执行命令并强制用图片返回结果，不受文本长度阈值影响                      |
| `/id`               | 查看自己的 Telegram ID                              |
| `/help`             | 查看帮助                                           |

会话编号从 1 开始，编号在被删除后不会重新分配。某条命令超时后对应会话会被终止，需要 `/new` 重建。

程序启动时会自动调用 `setMyCommands` 把上述命令注册到 Telegram 的命令菜单（等价于在 BotFather 里执行 `/setcommands`），无需手动维护。注册失败只会记录日志，不影响机器人运行。注意：之后如果你在 BotFather 里手动改了命令列表，下次重启会被程序里的定义覆盖。

## 4. 一键安装脚本

一行命令下载安装脚本并执行（按你的网络环境选择其一）：

```bash
# 国内环境（jsDelivr 加速）
curl -fsSL https://cdn.jsdelivr.net/gh/comdotwww/telegram-shell-bot@master/install.sh -o install.sh && sudo bash install.sh

# 国际环境（GitHub 源站）
curl -fsSL https://raw.githubusercontent.com/comdotwww/telegram-shell-bot/master/install.sh -o install.sh && sudo bash install.sh
```

脚本会先询问网络环境：

- **国内环境（选 1）**：源码走 `https://cdn.jsdelivr.net/gh/comdotwww/telegram-shell-bot@master`，Go 走国内镜像。
- **国际环境（选 2）**：源码走 `git clone https://github.com/comdotwww/telegram-shell-bot.git -b master`，Go 走官方源。

脚本会优先检查仓库自带的二进制是否匹配当前架构：匹配且可运行则直接使用，否则现场编译；系统没有合适的 Go 时会自动下载对应架构的版本，无需预先安装。脚本还会下载一份等宽中文字体（Noto Sans Mono CJK SC，约 16MB）到 `/opt/telegram-shell-bot/fonts/` 并写入 `FONT_PATH`，因此即使服务器没有安装任何中文字体，长文本图片里的中文也能正常显示。随后提示输入 Bot Token 和允许的用户 ID，自动写入 `/opt/telegram-shell-bot/.env`（权限 600）。如果留空，服务不会启动，手动填好 `.env` 后执行 `systemctl start telegram-shell-bot` 即可。

安装结果：

| 项目         | 路径                                                            |
| ---------- | ------------------------------------------------------------- |
| 可执行文件      | `/opt/telegram-shell-bot/telegram-shell-bot`                  |
| 配置文件       | `/opt/telegram-shell-bot/.env`                                |
| 中文字体       | `/opt/telegram-shell-bot/fonts/NotoSansMonoCJKsc-Regular.otf` |
| systemd 单元 | `/etc/systemd/system/telegram-shell-bot.service`              |
| 运行用户       | `root`                                                        |

前置条件：root 权限、curl；国际环境还需要 git。Go 非必需，脚本会在需要编译时自动下载。

## 5. systemd 后台运行示例

```ini
[Unit]
Description=Telegram Shell Bot
After=network-online.target

[Service]
Type=simple
User=root
WorkingDirectory=/opt/telegram-shell-bot
EnvironmentFile=/opt/telegram-shell-bot/.env
ExecStart=/opt/telegram-shell-bot/telegram-shell-bot
Restart=always
RestartSec=5
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now telegram-shell-bot
journalctl -u telegram-shell-bot -f
```

## 6. 实现要点

- **API 层**（`telegram.go`）：直接用 `net/http` 调用 Bot API，不依赖第三方 Telegram SDK。
  - `getUpdates?offset=N&timeout=30&allowed_updates=["message"]` 长轮询；用 `update_id + 1` 维护 offset。
  - `sendMessage` 不传 `parse_mode`，避免 shell 输出里的 `<`、`*` 被当成 Markdown/HTML。
  - `sendPhoto` 用 `multipart/form-data` 上传 PNG，带 caption 和 `reply_to_message_id`。
  - `setMyCommands` 在启动时注册命令菜单；`/img` 走的仍是普通命令执行，只是把 `forceImage` 传给结果发送逻辑，跳过文本阈值判断。
- **会话层**（`session.go`）：每个会话是一个常驻 `bash --noprofile --norc` 进程。命令写入 stdin，并在末尾追加 `printf '唯一随机标记'`，读到该标记即认为命令结束；stdout 与 stderr 合并返回。每个会话有互斥锁，同一时刻只执行一条命令。
- **渲染层**（`render.go`）：去掉 ANSI 色码与控制字符，按像素宽度折行，渲染成终端风格 PNG；字体优先选择系统里的等宽中文字面，未找到时依次回退到项目自带字体、系统字体、Go 内置字体。
- **消息层**（`bot.go`）：按用户建立有序队列，保证同一用户的命令串行执行、不同用户互不阻塞；白名单外的用户直接拒绝。
- **审计层**（`audit.go`）：用户命令不再打印到标准输出（因此不会进入 systemd journal），而是写入 `AUDIT_LOG_PATH` 指定文件。每天一个 `commands-YYYY-MM-DD.log`，跨天或重启时自动 gzip 压缩为 `.log.gz`，并删除超过 `AUDIT_KEEP_DAYS` 天的归档；目录权限 0700、文件权限 0600。

## 7. 安全建议

- 务必配置 `ALLOWED_USER_IDS`；程序在白名单为空时会直接退出。
- 不要用 root 运行机器人。建议创建专用系统用户，并通过 `sudoers` 仅开放确实需要的命令。
- `WORKDIR` 设置为最小可用目录，避免把整个文件系统暴露给会话。
- 启动 Shell 时会过滤名字含 `TOKEN` / `SECRET` / `PASSWORD` / `_KEY` 的环境变量以及 `ALLOWED_USER_IDS`，防止用户在会话里用 `env` 读到 Bot Token 或其它密钥。
- 需要交互输入（如 `cat` 不带文件、vim、top）的命令不适用；它们会等待 stdin 直到超时。
- 所有命令都会写入独立审计日志（含用户 ID 与时间，命令中的换行会转义），默认保留 30 天并压缩归档，不会刷屏 journald。

## 8. 参考

- Telegram Bot API 官方文档：<https://core.telegram.org/bots/api>
- 机器可读版文档：<https://core.telegram.org/bots/api.md>
