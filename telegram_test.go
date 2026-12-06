package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSetMyCommands(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ = io.ReadAll(req.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()

	api := NewBotAPI(&Config{Token: "token", APIBase: srv.URL})
	err := api.SetMyCommands(context.Background(), []BotCommand{{Command: "img", Description: "强制图片返回"}})
	if err != nil {
		t.Fatalf("setMyCommands 失败: %v", err)
	}
	var params struct {
		Commands []BotCommand `json:"commands"`
	}
	if err := json.Unmarshal(body, &params); err != nil {
		t.Fatalf("请求体解析失败: %v", err)
	}
	if len(params.Commands) != 1 || params.Commands[0].Command != "img" ||
		params.Commands[0].Description != "强制图片返回" {
		t.Fatalf("命令菜单参数错误: %s", body)
	}
}

func TestBotAPIRequests(t *testing.T) {
	type record struct {
		path string
		body []byte
		typ  string
	}
	var records []record

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		records = append(records, record{req.URL.Path, body, req.Header.Get("Content-Type")})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(req.URL.Path, "/getUpdates"):
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":7,"message":{"message_id":3,"from":{"id":42,"first_name":"tester"},"chat":{"id":42,"type":"private"},"text":"pwd"}}]}`))
		case strings.HasSuffix(req.URL.Path, "/sendPhoto"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":99,"chat":{"id":42,"type":"private"}}}`))
		}
	}))
	defer srv.Close()

	api := NewBotAPI(&Config{Token: "123:ABC", APIBase: srv.URL})
	ctx := context.Background()

	updates, err := api.GetUpdates(ctx, 7, 1)
	if err != nil || len(updates) != 1 || updates[0].Message.Text != "pwd" {
		t.Fatalf("getUpdates 解析失败: %v %+v", err, updates)
	}
	var getParams map[string]any
	_ = json.Unmarshal(records[0].body, &getParams)
	if getParams["offset"] != float64(7) || getParams["timeout"] != float64(1) {
		t.Fatalf("getUpdates 参数错误: %s", records[0].body)
	}

	msg, err := api.SendMessage(ctx, 42, "hello", 3)
	if err != nil || msg == nil || msg.MessageID != 99 {
		t.Fatalf("sendMessage 失败: %v %+v", err, msg)
	}
	if !strings.HasPrefix(records[1].typ, "application/json") {
		t.Fatalf("sendMessage Content-Type 错误: %s", records[1].typ)
	}

	if err := api.SendPhoto(ctx, 42, []byte("fake-png"), "caption", 3); err != nil {
		t.Fatalf("sendPhoto 失败: %v", err)
	}
	if !strings.HasPrefix(records[2].typ, "multipart/form-data") ||
		!bytes.Contains(records[2].body, []byte(`name="photo"`)) ||
		!bytes.Contains(records[2].body, []byte("fake-png")) {
		t.Fatalf("sendPhoto multipart 内容错误: %s", records[2].typ)
	}
}
