package main

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuditLogWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.log")

	a, err := NewAuditLogger(path, 7)
	if err != nil {
		t.Fatalf("创建审计日志失败: %v", err)
	}
	a.Log(12345, "@tester", "echo hi\nsecond line")
	a.Close()

	today := time.Now().Format(auditDayLayout)
	data, err := os.ReadFile(filepath.Join(dir, "commands-"+today+".log"))
	if err != nil {
		t.Fatalf("读取当天日志失败: %v", err)
	}
	line := string(data)
	if !strings.Contains(line, "uid=12345") || !strings.Contains(line, `user="@tester"`) {
		t.Fatalf("日志缺少用户标识: %q", line)
	}
	if !strings.Contains(line, `cmd="echo hi\nsecond line"`) {
		t.Fatalf("命令换行未转义: %q", line)
	}
}

func TestAuditLogCompressAndCleanup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.log")

	// 制造昨天的日志（应被压缩）和很久以前的归档（应被清理）
	yesterday := time.Now().AddDate(0, 0, -1).Format(auditDayLayout)
	oldLog := filepath.Join(dir, "commands-"+yesterday+".log")
	if err := os.WriteFile(oldLog, []byte("yesterday\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ancientGz := filepath.Join(dir, "commands-2020-01-02.log.gz")
	if err := os.WriteFile(ancientGz, []byte("ancient"), 0600); err != nil {
		t.Fatal(err)
	}

	a, err := NewAuditLogger(path, 7)
	if err != nil {
		t.Fatalf("创建审计日志失败: %v", err)
	}
	defer a.Close()

	if _, err := os.Stat(oldLog); !os.IsNotExist(err) {
		t.Fatalf("旧日志未被压缩: %v", err)
	}
	if _, err := os.Stat(ancientGz); !os.IsNotExist(err) {
		t.Fatalf("过期归档未被清理: %v", err)
	}

	f, err := os.Open(oldLog + ".gz")
	if err != nil {
		t.Fatalf("压缩归档不存在: %v", err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("归档不是合法 gzip: %v", err)
	}
	defer zr.Close()
	data, err := io.ReadAll(zr)
	if err != nil || string(data) != "yesterday\n" {
		t.Fatalf("归档内容错误: %q %v", data, err)
	}
}
