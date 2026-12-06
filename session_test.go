package main

import (
	"strings"
	"testing"
	"time"
)

func testManager() *Manager {
	return NewManager(&Config{
		Shell:          "/bin/bash",
		WorkDir:        "/tmp",
		CommandTimeout: 5 * time.Second,
		MaxSessions:    3,
	})
}

func TestSessionKeepsState(t *testing.T) {
	m := testManager()
	defer m.CloseAll()

	s, err := m.Create(1001, "test")
	if err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}

	out, err := s.Exec("cd /tmp && export WB_TEST=hello && echo first")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "first") {
		t.Fatalf("输出不符合预期: %q", out)
	}

	// cd 与 export 的状态必须在下一条命令中保留
	out, err = s.Exec("pwd && echo $WB_TEST")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "/tmp") || !strings.Contains(out, "hello") {
		t.Fatalf("会话状态未保持: %q", out)
	}
}

func TestSessionStderrAndFailure(t *testing.T) {
	m := testManager()
	defer m.CloseAll()

	s, _ := m.Create(1002, "err")
	out, err := s.Exec("echo to_stderr >&2; echo to_stdout")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "to_stderr") || !strings.Contains(out, "to_stdout") {
		t.Fatalf("stderr 未合并: %q", out)
	}

	out, _ = s.Exec("false; echo rc=$?")
	if !strings.Contains(out, "rc=1") {
		t.Fatalf("退出码不正确: %q", out)
	}
}

func TestManagerDeleteAndSwitch(t *testing.T) {
	m := testManager()
	defer m.CloseAll()

	a, _ := m.Create(2001, "a")
	b, _ := m.Create(2001, "b")
	if a.ID != "1" || b.ID != "2" {
		t.Fatalf("会话编号错误: %s %s", a.ID, b.ID)
	}

	active, _ := m.Active(2001)
	if active.ID != "2" {
		t.Fatalf("当前会话应为 2，实际为 %s", active.ID)
	}

	switched, err := m.Use(2001, "1")
	if err != nil || switched.ID != "1" {
		t.Fatalf("切换会话失败: %v", err)
	}

	n, err := m.Delete(2001, "1")
	if err != nil || n != 1 {
		t.Fatalf("删除会话失败: %v", err)
	}

	list, current := m.List(2001)
	if current != "2" || !strings.Contains(list, "#2") {
		t.Fatalf("删除后状态错误: current=%s list=%q", current, list)
	}

	if _, err := m.Delete(2001, "all"); err != nil {
		t.Fatalf("删除全部失败: %v", err)
	}
	list, current = m.List(2001)
	if current != "" || !strings.Contains(list, "暂无会话") {
		t.Fatalf("清空后状态错误: current=%s list=%q", current, list)
	}
}
