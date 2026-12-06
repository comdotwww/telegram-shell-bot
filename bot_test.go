package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitCommand(t *testing.T) {
	cases := []struct {
		in       string
		wantName string
		wantArgs string
	}{
		{"/img ls -la", "/img", "ls -la"},
		{"/img@MyBot echo hi", "/img", "echo hi"},
		{"/img\npwd", "/img", "pwd"},
		{"/NEW", "/new", ""},
		{"echo hello", "", "echo hello"},
	}
	for _, c := range cases {
		name, args := splitCommand(c.in)
		if name != c.wantName || args != c.wantArgs {
			t.Errorf("splitCommand(%q) = (%q, %q), want (%q, %q)", c.in, name, args, c.wantName, c.wantArgs)
		}
	}
}

func TestForceImageSkipsTextMessage(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		paths = append(paths, req.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer srv.Close()

	cfg := &Config{Token: "token", APIBase: srv.URL, MaxTextChars: 100000}
	bot := NewBot(NewBotAPI(cfg), cfg, nil, NewRenderer("", 90), nil)
	msg := &Message{
		MessageID: 1,
		Chat:      Chat{ID: 42, Type: "private"},
		From:      &User{ID: 42},
	}

	// 输出很短，但 forceImage=true 时仍必须走图片
	bot.sendResult(context.Background(), msg, "short output", "1", true)

	var sentPhoto, sentMessage bool
	for _, p := range paths {
		if strings.HasSuffix(p, "/sendPhoto") {
			sentPhoto = true
		}
		if strings.HasSuffix(p, "/sendMessage") {
			sentMessage = true
		}
	}
	if !sentPhoto || sentMessage {
		t.Fatalf("forceImage 发送行为错误: sendPhoto=%v sendMessage=%v paths=%v", sentPhoto, sentMessage, paths)
	}
}
