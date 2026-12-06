package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// BotAPI 是 Telegram Bot API 的极简 HTTP 客户端，仅实现本机器人需要的接口。
// 参考：https://core.telegram.org/bots/api
type BotAPI struct {
	base   string
	client *http.Client
}

type Update struct {
	UpdateID int      `json:"update_id"`
	Message  *Message `json:"message"`
}

type Message struct {
	MessageID int    `json:"message_id"`
	From      *User  `json:"from"`
	Chat      Chat   `json:"chat"`
	Text      string `json:"text"`
}

type User struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type apiEnvelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
}

func NewBotAPI(cfg *Config) *BotAPI {
	return &BotAPI{
		base:   strings.TrimRight(cfg.APIBase, "/") + "/bot" + cfg.Token + "/",
		client: &http.Client{Timeout: 2 * time.Minute},
	}
}

// call 向指定 Bot API 方法发送 JSON 请求，并把 result 反序列化到 dst。
func (b *BotAPI) call(ctx context.Context, method string, params map[string]any, dst any) error {
	if params == nil {
		params = map[string]any{}
	}
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("序列化 %s 参数失败: %w", method, err)
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 %s 失败: %w", method, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}

	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("解析 %s 响应失败: %w", method, err)
	}
	if !env.OK {
		return fmt.Errorf("Telegram %s 返回错误 %d: %s", method, env.ErrorCode, env.Description)
	}
	if dst != nil && len(env.Result) > 0 && string(env.Result) != "null" {
		if err := json.Unmarshal(env.Result, dst); err != nil {
			return fmt.Errorf("解析 %s result 失败: %w", method, err)
		}
	}
	return nil
}

// GetMe 用于启动时校验 Token。
func (b *BotAPI) GetMe(ctx context.Context) (*User, error) {
	var me User
	if err := b.call(ctx, "getMe", nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

// BotCommand 对应 Bot API 的 BotCommand 对象，用于注册命令菜单。
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// SetMyCommands 设置机器人命令菜单（等价于在 BotFather 里执行 /setcommands）。
func (b *BotAPI) SetMyCommands(ctx context.Context, commands []BotCommand) error {
	return b.call(ctx, "setMyCommands", map[string]any{"commands": commands}, nil)
}

// GetUpdates 使用长轮询拉取新消息。
func (b *BotAPI) GetUpdates(ctx context.Context, offset, timeout int) ([]Update, error) {
	params := map[string]any{
		"offset":          offset,
		"timeout":         timeout,
		"allowed_updates": []string{"message"},
	}
	var updates []Update
	if err := b.call(ctx, "getUpdates", params, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

// SendMessage 发送纯文本消息（不指定 parse_mode，避免输出内容被当成 Markdown/HTML 解析）。
func (b *BotAPI) SendMessage(ctx context.Context, chatID int64, text string, replyTo int) (*Message, error) {
	params := map[string]any{"chat_id": chatID, "text": text}
	if replyTo != 0 {
		params["reply_to_message_id"] = replyTo
	}
	var msg Message
	if err := b.call(ctx, "sendMessage", params, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

// DeleteMessage 删除"执行中"提示消息；群聊里机器人不是管理员时会失败，调用方可忽略。
func (b *BotAPI) DeleteMessage(ctx context.Context, chatID int64, messageID int) error {
	return b.call(ctx, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	}, nil)
}

// SendPhoto 以 multipart/form-data 上传图片，对应 Bot API 的 sendPhoto 方法。
func (b *BotAPI) SendPhoto(ctx context.Context, chatID int64, photo []byte, caption string, replyTo int) error {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}
	if replyTo != 0 {
		_ = w.WriteField("reply_to_message_id", strconv.Itoa(replyTo))
	}
	part, err := w.CreateFormFile("photo", "output.png")
	if err != nil {
		return err
	}
	if _, err := part.Write(photo); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+"sendPhoto", &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("上传图片失败: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("解析 sendPhoto 响应失败: %w", err)
	}
	if !env.OK {
		return fmt.Errorf("Telegram sendPhoto 返回错误 %d: %s", env.ErrorCode, env.Description)
	}
	return nil
}
