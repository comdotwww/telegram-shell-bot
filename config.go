package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 保存机器人运行所需的全部配置。
type Config struct {
	Token          string
	AllowedUsers   map[int64]struct{}
	PollTimeout    int
	CommandTimeout time.Duration
	MaxTextChars   int
	MaxSessions    int
	MaxLinesPerImg int
	Shell          string
	WorkDir        string
	FontPath       string
	APIBase        string
	AuditLogPath   string
	AuditKeepDays  int
}

// LoadConfig 从环境变量读取配置。出于安全考虑，白名单未配置时直接拒绝启动。
func LoadConfig() (*Config, error) {
	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" {
		return nil, fmt.Errorf("未设置环境变量 TELEGRAM_BOT_TOKEN")
	}

	allowed := make(map[int64]struct{})
	for _, raw := range strings.Split(os.Getenv("ALLOWED_USER_IDS"), ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("ALLOWED_USER_IDS 中的 %q 不是合法的用户 ID", raw)
		}
		allowed[id] = struct{}{}
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("必须设置 ALLOWED_USER_IDS（逗号分隔的 Telegram 用户 ID），否则任何人都能控制服务器")
	}

	workDir := os.Getenv("WORKDIR")
	if workDir == "" {
		workDir = "/"
	}
	if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("WORKDIR %q 不存在或不是目录", workDir)
	}

	shell := os.Getenv("SHELL_PATH")
	if shell == "" {
		shell = "/bin/bash"
	}

	apiBase := strings.TrimSpace(os.Getenv("TELEGRAM_API_BASE"))
	if apiBase == "" {
		apiBase = "https://api.telegram.org"
	}

	auditPath := strings.TrimSpace(os.Getenv("AUDIT_LOG_PATH"))
	if auditPath == "" {
		// 相对路径，落在 systemd 的 WorkingDirectory 下
		auditPath = "logs/commands.log"
	}

	return &Config{
		Token:          token,
		AllowedUsers:   allowed,
		PollTimeout:    envInt("POLL_TIMEOUT", 30),
		CommandTimeout: time.Duration(envInt("COMMAND_TIMEOUT", 60)) * time.Second,
		MaxTextChars:   envInt("MAX_TEXT_CHARS", 3500),
		MaxSessions:    envInt("MAX_SESSIONS", 8),
		MaxLinesPerImg: envInt("MAX_LINES_PER_IMAGE", 90),
		Shell:          shell,
		WorkDir:        workDir,
		FontPath:       strings.TrimSpace(os.Getenv("FONT_PATH")),
		APIBase:        apiBase,
		AuditLogPath:   auditPath,
		AuditKeepDays:  envInt("AUDIT_KEEP_DAYS", 30),
	}, nil
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}
