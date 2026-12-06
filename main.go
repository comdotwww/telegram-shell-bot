package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	cfg, err := LoadConfig()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}

	api := NewBotAPI(cfg)
	sessions := NewManager(cfg)
	renderer := NewRenderer(cfg.FontPath, cfg.MaxLinesPerImg)

	audit, err := NewAuditLogger(cfg.AuditLogPath, cfg.AuditKeepDays)
	if err != nil {
		log.Fatalf("初始化审计日志失败: %v", err)
	}
	defer audit.Close()

	bot := NewBot(api, cfg, sessions, renderer, audit)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	log.Printf("机器人启动，命令超时 %s，文本阈值 %d 字符/张", cfg.CommandTimeout, cfg.MaxTextChars)
	if err := bot.Run(ctx); err != nil {
		log.Fatalf("运行失败: %v", err)
	}
	sessions.CloseAll()
	log.Println("已退出")
}
