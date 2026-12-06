package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const helpText = `Shell Bot 使用说明

/new [名称]        新建一个 shell 会话并切换过去
/sessions          列出全部会话（* 表示当前会话）
/use <编号>        切换到指定会话
/delete [编号|all] 删除会话，默认是当前会话
/img <命令>        执行命令并强制用图片返回结果
/id                查看你的 Telegram ID（用于配置白名单）
/help              显示本说明

直接发送任意文本即可在当前会话执行命令，例如：
  pwd
  ls -la
  cd /tmp && df -h

会话会保留 cd、export 等状态；每条命令超时后会终止对应会话。`

// botCommands 在启动时自动注册到 Telegram 命令菜单，无需在 BotFather 手动维护。
var botCommands = []BotCommand{
	{Command: "new", Description: "新建 shell 会话并切换"},
	{Command: "sessions", Description: "列出全部会话"},
	{Command: "use", Description: "切换到指定会话"},
	{Command: "delete", Description: "删除会话（默认当前）"},
	{Command: "img", Description: "执行命令并强制用图片返回"},
	{Command: "id", Description: "查看你的 Telegram ID"},
	{Command: "help", Description: "查看帮助说明"},
}

// Bot 负责长轮询、按用户串行分发消息，并把执行结果发回对话。
type Bot struct {
	api      *BotAPI
	cfg      *Config
	sessions *Manager
	renderer *Renderer
	audit    *AuditLogger
	queues   sync.Map // map[int64]chan *Message，每个用户一个有序队列
}

func NewBot(api *BotAPI, cfg *Config, sessions *Manager, renderer *Renderer, audit *AuditLogger) *Bot {
	return &Bot{api: api, cfg: cfg, sessions: sessions, renderer: renderer, audit: audit}
}

func (b *Bot) Run(ctx context.Context) error {
	me, err := b.api.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("连接 Telegram 失败，请检查 Token 与网络: %w", err)
	}
	log.Printf("已连接 Telegram: @%s；授权用户 %d 个；工作目录 %s", me.Username, len(b.cfg.AllowedUsers), b.cfg.WorkDir)

	// 启动时注册命令菜单；注册失败不影响机器人继续运行。
	if err := b.api.SetMyCommands(ctx, botCommands); err != nil {
		log.Printf("注册命令菜单失败: %v", err)
	} else {
		log.Printf("已自动注册 %d 个命令到 Telegram 菜单", len(botCommands))
	}

	offset := 0
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		updates, err := b.api.GetUpdates(ctx, offset, b.cfg.PollTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Printf("getUpdates 失败: %v，%.0f 秒后重试", err, backoff.Seconds())
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 2 * time.Second

		for _, u := range updates {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			if u.Message == nil || u.Message.From == nil || u.Message.Text == "" {
				continue
			}
			b.enqueue(ctx, u.Message)
		}
	}
}

// enqueue 把消息放进对应用户的队列，保证同一用户的命令按到达顺序执行。
func (b *Bot) enqueue(ctx context.Context, msg *Message) {
	uid := msg.From.ID
	value, loaded := b.queues.LoadOrStore(uid, make(chan *Message, 32))
	queue := value.(chan *Message)
	if !loaded {
		go b.worker(ctx, uid, queue)
	}
	select {
	case queue <- msg:
	default:
		b.reply(ctx, msg.Chat.ID, "消息队列已满，请稍后再试。", msg.MessageID)
	}
}

func (b *Bot) worker(ctx context.Context, uid int64, queue <-chan *Message) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-queue:
			b.handleMessage(ctx, msg)
		}
	}
}

func (b *Bot) reply(ctx context.Context, chatID int64, text string, replyTo int) {
	if _, err := b.api.SendMessage(ctx, chatID, text, replyTo); err != nil {
		log.Printf("回复失败: %v", err)
	}
}

// splitCommand 解析 "/new@BotName xxx" 形式的命令名与参数。
func splitCommand(text string) (string, string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", text
	}
	idx := strings.IndexAny(text, " \n")
	if idx < 0 {
		return strings.ToLower(strings.SplitN(text, "@", 2)[0]), ""
	}
	name := strings.ToLower(strings.SplitN(text[:idx], "@", 2)[0])
	args := strings.TrimSpace(text[idx:])
	return name, args
}

func (b *Bot) handleMessage(ctx context.Context, msg *Message) {
	uid := msg.From.ID
	if _, ok := b.cfg.AllowedUsers[uid]; !ok {
		b.reply(ctx, msg.Chat.ID,
			fmt.Sprintf("未授权。你的 Telegram ID 是 %d，请让管理员把它加入 ALLOWED_USER_IDS 后重启机器人。", uid),
			msg.MessageID)
		return
	}

	name, args := splitCommand(msg.Text)
	// 用户命令只写入独立审计日志文件，不进入 journald
	if msg.From.Username != "" {
		b.audit.Log(uid, "@"+msg.From.Username, msg.Text)
	} else {
		b.audit.Log(uid, msg.From.FirstName, msg.Text)
	}

	switch name {
	case "/start", "/help":
		b.reply(ctx, msg.Chat.ID, helpText, msg.MessageID)

	case "/id":
		b.reply(ctx, msg.Chat.ID, fmt.Sprintf("你的 Telegram ID: %d\n用户名: @%s", uid, msg.From.Username), msg.MessageID)

	case "/new":
		s, err := b.sessions.Create(uid, args)
		if err != nil {
			b.reply(ctx, msg.Chat.ID, "新建会话失败: "+err.Error(), msg.MessageID)
			return
		}
		b.reply(ctx, msg.Chat.ID,
			fmt.Sprintf("已新建并切换到会话 #%s（工作目录 %s）。", s.ID, b.cfg.WorkDir), msg.MessageID)

	case "/sessions", "/ls":
		list, active := b.sessions.List(uid)
		title := "当前会话列表"
		if active != "" {
			title += "（当前 #" + active + "）"
		}
		b.reply(ctx, msg.Chat.ID, title+"\n"+list, msg.MessageID)

	case "/use":
		if args == "" {
			b.reply(ctx, msg.Chat.ID, "用法：/use <编号>，例如 /use 2", msg.MessageID)
			return
		}
		s, err := b.sessions.Use(uid, args)
		if err != nil {
			b.reply(ctx, msg.Chat.ID, err.Error(), msg.MessageID)
			return
		}
		b.reply(ctx, msg.Chat.ID, fmt.Sprintf("已切换到会话 #%s。", s.ID), msg.MessageID)

	case "/delete", "/del":
		n, err := b.sessions.Delete(uid, args)
		if err != nil {
			b.reply(ctx, msg.Chat.ID, err.Error(), msg.MessageID)
			return
		}
		b.reply(ctx, msg.Chat.ID, fmt.Sprintf("已删除 %d 个会话。", n), msg.MessageID)

	case "/img":
		if args == "" {
			b.reply(ctx, msg.Chat.ID, "用法：/img <命令>，例如 /img ls -la", msg.MessageID)
			return
		}
		b.execute(ctx, msg, args, true)

	case "":
		b.execute(ctx, msg, msg.Text, false)

	default:
		b.reply(ctx, msg.Chat.ID, "未知命令: "+name+"\n发送 /help 查看可用命令。", msg.MessageID)
	}
}

func (b *Bot) execute(ctx context.Context, msg *Message, command string, forceImage bool) {
	session, err := b.sessions.Active(msg.From.ID)
	if err != nil {
		b.reply(ctx, msg.Chat.ID, err.Error(), msg.MessageID)
		return
	}

	// 长命令期间先给一个即时反馈，执行结束后删除。
	var pendingID int
	if sent, err := b.api.SendMessage(ctx, msg.Chat.ID, " executing... ", msg.MessageID); err == nil && sent != nil {
		pendingID = sent.MessageID
	}

	out, err := session.Exec(command)
	if err != nil {
		out += "\n[错误] " + err.Error()
	}
	if pendingID != 0 {
		_ = b.api.DeleteMessage(ctx, msg.Chat.ID, pendingID)
	}
	b.sendResult(ctx, msg, out, session.ID, forceImage)
}

func (b *Bot) sendResult(ctx context.Context, msg *Message, out, sessionID string, forceImage bool) {
	out = strings.TrimRight(out, "\n")
	if out == "" {
		out = "(命令执行完成，无输出)"
	}
	text := stripANSI(out)

	if !forceImage && utf8.RuneCountInString(text) <= b.cfg.MaxTextChars {
		if _, err := b.api.SendMessage(ctx, msg.Chat.ID, text, msg.MessageID); err == nil {
			return
		} else {
			log.Printf("文本发送失败，尝试改用图片: %v", err)
		}
	}

	pictures, err := b.renderer.Render(out, "Shell 输出 · 会话 #"+sessionID)
	if err != nil {
		b.reply(ctx, msg.Chat.ID, "生成结果图片失败: "+err.Error(), msg.MessageID)
		return
	}
	for i, pic := range pictures {
		prefix := "输出内容较长，已转为图片"
		if forceImage {
			prefix = "已按要求以图片返回"
		}
		caption := prefix
		if len(pictures) > 1 {
			caption = fmt.Sprintf("%s（%d/%d）", prefix, i+1, len(pictures))
		}
		if err := b.api.SendPhoto(ctx, msg.Chat.ID, pic, caption, msg.MessageID); err != nil {
			log.Printf("发送第 %d 张图片失败: %v", i+1, err)
			b.reply(ctx, msg.Chat.ID, fmt.Sprintf("发送第 %d 张图片失败: %v", i+1, err), msg.MessageID)
		}
	}
}
