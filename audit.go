package main

import (
	"compress/gzip"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const auditDayLayout = "2006-01-02"

// AuditLogger 把用户命令记录到独立日志文件，按天分片并自动压缩旧文件。
// 这样命令内容不会进入 systemd journal，日志文件总量也保持可控。
type AuditLogger struct {
	dir      string
	base     string
	keepDays int

	mu   sync.Mutex
	day  string
	file *os.File
}

// NewAuditLogger 根据文件路径创建审计日志器。
// 例如 path = "logs/commands.log" 时，实际文件为 logs/commands-2026-12-06.log，
// 隔天的文件会被压缩为 logs/commands-2026-12-05.log.gz。
func NewAuditLogger(path string, keepDays int) (*AuditLogger, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("审计日志路径不能为空")
	}
	if keepDays <= 0 {
		keepDays = 30
	}
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), ".log")
	if base == "" || base == "." {
		return nil, fmt.Errorf("审计日志文件名无效: %q", path)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建审计日志目录失败: %w", err)
	}

	a := &AuditLogger{dir: dir, base: base, keepDays: keepDays}
	if err := a.rotate(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *AuditLogger) dailyPath(day string) string {
	return filepath.Join(a.dir, fmt.Sprintf("%s-%s.log", a.base, day))
}

// rotate 压缩非当天的日志、清理过期归档，并确保当天的日志文件已打开。
func (a *AuditLogger) rotate() error {
	today := time.Now().Format(auditDayLayout)
	if a.day == today && a.file != nil {
		return nil
	}

	if a.file != nil {
		_ = a.file.Close()
		a.file = nil
	}

	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return fmt.Errorf("读取审计日志目录失败: %w", err)
	}
	prefix := a.base + "-"
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".log") {
			continue
		}
		day := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".log")
		if day == today {
			continue
		}
		if err := gzipFile(filepath.Join(a.dir, name)); err != nil {
			log.Printf("压缩审计日志 %s 失败: %v", name, err)
		} else {
			log.Printf("已压缩审计日志 %s", name)
		}
	}
	a.cleanupOld()

	f, err := os.OpenFile(a.dailyPath(today), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("打开当天审计日志失败: %w", err)
	}
	a.file = f
	a.day = today
	return nil
}

// cleanupOld 删除超过保留天数的 .gz 归档。
func (a *AuditLogger) cleanupOld() {
	cutoff := time.Now().AddDate(0, 0, -a.keepDays)
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return
	}
	prefix := a.base + "-"
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".log.gz") {
			continue
		}
		day := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".log.gz")
		t, err := time.Parse(auditDayLayout, day)
		if err == nil && t.Before(cutoff) {
			if err := os.Remove(filepath.Join(a.dir, name)); err == nil {
				log.Printf("已清理过期审计日志 %s", name)
			}
		}
	}
}

// Log 写入一条命令记录。命令中的换行会被转义，保证一行一条记录。
func (a *AuditLogger) Log(userID int64, username, command string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := a.rotate(); err != nil {
		log.Printf("审计日志轮转失败: %v", err)
		return
	}
	line := fmt.Sprintf("%s uid=%d user=%s cmd=%s\n",
		time.Now().Format("2006-01-02 15:04:05"),
		userID, strconv.Quote(username), strconv.Quote(command))
	if _, err := io.WriteString(a.file, line); err != nil {
		log.Printf("写入审计日志失败: %v", err)
	}
}

// Close 关闭当前日志文件。
func (a *AuditLogger) Close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.file != nil {
		_ = a.file.Close()
		a.file = nil
	}
}

// gzipFile 把文件压缩为 .gz 后删除原文件；先写临时文件再重命名，避免中断产生半截归档。
func gzipFile(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := path + ".gz.tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	if _, err := io.Copy(zw, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path+".gz"); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Remove(path)
}
