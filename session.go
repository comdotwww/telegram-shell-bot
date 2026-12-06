package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Session 是一个持久的 bash 会话：命令依次写入同一个进程的 stdin，
// 因此 cd / export 等状态可以在多条命令之间保留。
type Session struct {
	ID       string
	Label    string
	UserID   int64
	Created  time.Time
	LastUsed time.Time

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *os.File
	reader  *bufio.Reader
	dead    atomic.Bool
	closed  bool
	mu      sync.Mutex
	timeout time.Duration
}

// newSession 启动一个干净的非交互 bash（仍会保持 cwd/变量状态）。
func newSession(userID int64, id, label, shell, workdir string, timeout time.Duration) (*Session, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("创建 stdin 管道失败: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, fmt.Errorf("创建 stdout 管道失败: %w", err)
	}

	cmd := exec.Command(shell, "--noprofile", "--norc")
	cmd.Dir = workdir
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = outW // stdout 与 stderr 合并返回
	cmd.Env = safeEnv(workdir)

	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, fmt.Errorf("启动 shell 失败: %w", err)
	}
	_ = inR.Close()
	_ = outW.Close()

	s := &Session{
		ID:       id,
		Label:    label,
		UserID:   userID,
		Created:  time.Now(),
		LastUsed: time.Now(),
		cmd:      cmd,
		stdin:    inW,
		stdout:   outR,
		reader:   bufio.NewReaderSize(outR, 64*1024),
		timeout:  timeout,
	}
	go s.waitLoop()
	return s, nil
}

// safeEnv 移除敏感环境变量，防止用户在会话里通过 env 直接读到 Bot Token。
func safeEnv(workdir string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, item := range os.Environ() {
		key := strings.SplitN(item, "=", 2)[0]
		upper := strings.ToUpper(key)
		if strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "SECRET") ||
			strings.Contains(upper, "PASSWORD") ||
			strings.Contains(upper, "_KEY") ||
			upper == "ALLOWED_USER_IDS" {
			continue
		}
		env = append(env, item)
	}
	env = append(env, "PWD="+workdir, "TERM=dumb")
	return env
}

func (s *Session) waitLoop() {
	_ = s.cmd.Wait()
	s.dead.Store(true)
}

func randomMarker() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "__WB_DONE_" + hex.EncodeToString(b) + "__", nil
}

// Exec 在会话中执行命令，并把输出返回。
// 实现方式：命令后追加一行 printf 唯一标记，读到标记即视为命令结束。
func (s *Session) Exec(command string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return "", errors.New("会话已删除，请用 /new 新建")
	}
	if s.dead.Load() {
		return "", errors.New("shell 进程已退出，请用 /new 新建会话")
	}
	s.LastUsed = time.Now()

	marker, err := randomMarker()
	if err != nil {
		return "", fmt.Errorf("生成标记失败: %w", err)
	}
	payload := command + "\n" + "printf '%s\\n' '" + marker + "'\n"
	if _, err := io.WriteString(s.stdin, payload); err != nil {
		s.dead.Store(true)
		return "", fmt.Errorf("写入 shell 失败: %w", err)
	}

	type readResult struct {
		text string
		err  error
	}
	resultCh := make(chan readResult, 1)
	go func() {
		var sb strings.Builder
		for {
			line, readErr := s.reader.ReadString('\n')
			sb.WriteString(line)
			if readErr != nil {
				resultCh <- readResult{sb.String(), readErr}
				return
			}
			if strings.TrimRight(line, "\r\n") == marker {
				resultCh <- readResult{sb.String(), nil}
				return
			}
		}
	}()

	select {
	case r := <-resultCh:
		out := strings.TrimSuffix(r.text, marker+"\n")
		if r.err != nil && !errors.Is(r.err, io.EOF) {
			return out, fmt.Errorf("读取输出失败: %w", r.err)
		}
		if !strings.Contains(r.text, marker) {
			s.dead.Store(true)
			return out, errors.New("shell 进程已退出（可能执行了 exit），请用 /new 新建会话")
		}
		return out, nil

	case <-time.After(s.timeout):
		s.killLocked()
		return "", fmt.Errorf("命令超时（%s），已终止该会话，请用 /new 新建", s.timeout)
	}
}

func (s *Session) killLocked() {
	if s.closed {
		return
	}
	s.closed = true
	s.dead.Store(true)
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	_ = s.stdin.Close()
	_ = s.stdout.Close()
}

// Close 终止会话进程，"/delete" 会调用它。
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.killLocked()
}

// Manager 管理每个用户的多个会话。
type Manager struct {
	mu         sync.Mutex
	users      map[int64]*userState
	shell      string
	workdir    string
	timeout    time.Duration
	maxSession int
}

type userState struct {
	sessions map[string]*Session
	order    []string
	active   string
	seq      int
}

func NewManager(cfg *Config) *Manager {
	return &Manager{
		users:      make(map[int64]*userState),
		shell:      cfg.Shell,
		workdir:    cfg.WorkDir,
		timeout:    cfg.CommandTimeout,
		maxSession: cfg.MaxSessions,
	}
}

func (m *Manager) stateLocked(userID int64) *userState {
	st := m.users[userID]
	if st == nil {
		st = &userState{sessions: make(map[string]*Session)}
		m.users[userID] = st
	}
	return st
}

func (m *Manager) createLocked(userID int64, label string) (*Session, error) {
	st := m.stateLocked(userID)
	if len(st.order) >= m.maxSession {
		return nil, fmt.Errorf("最多只能创建 %d 个会话，请先 /delete 删除", m.maxSession)
	}
	st.seq++
	id := strconv.Itoa(st.seq)
	if label == "" {
		label = "shell-" + id
	}
	s, err := newSession(userID, id, label, m.shell, m.workdir, m.timeout)
	if err != nil {
		return nil, err
	}
	st.sessions[id] = s
	st.order = append(st.order, id)
	st.active = id
	return s, nil
}

// Create 为用户新建一个会话并自动设为当前会话。
func (m *Manager) Create(userID int64, label string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createLocked(userID, label)
}

// Active 返回当前会话；如果用户还没有会话，自动创建一个 default。
func (m *Manager) Active(userID int64) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(userID)
	if len(st.order) == 0 {
		return m.createLocked(userID, "default")
	}
	if s := st.sessions[st.active]; s != nil && !s.dead.Load() {
		return s, nil
	}
	// 当前会话已失效时，自动切到第一个还活着的会话
	for _, id := range st.order {
		if s := st.sessions[id]; s != nil && !s.dead.Load() {
			st.active = id
			return s, nil
		}
	}
	return nil, errors.New("没有可用会话，请用 /new 新建")
}

// List 返回用户的会话列表摘要和当前会话 ID。
func (m *Manager) List(userID int64) (string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(userID)
	if len(st.order) == 0 {
		return "（暂无会话，发送任意命令会自动创建）", ""
	}
	var sb strings.Builder
	for _, id := range st.order {
		s := st.sessions[id]
		mark := " "
		if id == st.active {
			mark = "*"
		}
		status := "运行中"
		if s.dead.Load() {
			status = "已终止"
		}
		fmt.Fprintf(&sb, "%s #%s  %-16s %s  %s\n", mark, id, s.Label, status, s.Created.Format("01-02 15:04"))
	}
	return sb.String(), st.active
}

// resolve 支持用 #编号 或会话 ID 定位会话。
func resolve(st *userState, key string) string {
	key = strings.TrimPrefix(strings.TrimSpace(key), "#")
	if _, ok := st.sessions[key]; ok {
		return key
	}
	if n, err := strconv.Atoi(key); err == nil && n >= 1 && n <= len(st.order) {
		return st.order[n-1]
	}
	return ""
}

// Use 切换当前会话。
func (m *Manager) Use(userID int64, key string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(userID)
	id := resolve(st, key)
	if id == "" {
		return nil, fmt.Errorf("找不到会话 %q，用 /sessions 查看", key)
	}
	s := st.sessions[id]
	if s.dead.Load() {
		return nil, fmt.Errorf("会话 #%s 已终止，请用 /new 新建", id)
	}
	st.active = id
	s.LastUsed = time.Now()
	return s, nil
}

// Delete 删除会话；key 为 "all" 时删除全部。
func (m *Manager) Delete(userID int64, key string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(userID)
	if len(st.order) == 0 {
		return 0, errors.New("当前没有会话")
	}

	var ids []string
	key = strings.TrimSpace(key)
	if key == "" {
		key = st.active
	}
	if strings.EqualFold(key, "all") {
		ids = append(ids, st.order...)
	} else if id := resolve(st, key); id != "" {
		ids = []string{id}
	} else {
		return 0, fmt.Errorf("找不到会话 %q，用 /sessions 查看", key)
	}

	for _, id := range ids {
		if s := st.sessions[id]; s != nil {
			s.Close()
			delete(st.sessions, id)
		}
	}
	remaining := make([]string, 0, len(st.order))
	for _, id := range st.order {
		if _, ok := st.sessions[id]; ok {
			remaining = append(remaining, id)
		}
	}
	st.order = remaining
	if _, ok := st.sessions[st.active]; !ok {
		if len(st.order) > 0 {
			st.active = st.order[0]
		} else {
			st.active = ""
		}
	}
	return len(ids), nil
}

// CloseAll 在程序退出时清理所有会话进程。
func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, st := range m.users {
		for _, s := range st.sessions {
			s.Close()
		}
	}
}
