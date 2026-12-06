#!/usr/bin/env bash
# Telegram Shell Bot 一键安装脚本
# 用法：sudo bash install.sh
#
# 核心策略：优先使用仓库自带的预编译二进制（若架构匹配且能运行）；
#          否则现场从源码编译；若系统没有合适的 Go，则按国内/国际环境自动下载安装。
set -euo pipefail

REPO_USER="comdotwww"
REPO_NAME="telegram-shell-bot"
BRANCH="master"
INSTALL_DIR="/opt/telegram-shell-bot"
SERVICE_NAME="telegram-shell-bot"
SERVICE_USER="root"

# 编译所需的最低 Go 版本（与 go.mod 的 go 1.21.4 对齐）
MIN_GO_VERSION="1.21.4"
# 自动下载的 Go 版本（1.21 系列最终补丁版）
GO_VERSION="1.21.13"

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

log()  { echo -e "${GREEN}[OK]${NC} $*"; }
warn() { echo -e "${YELLOW}[提示]${NC} $*"; }
fail() { echo -e "${RED}[错误]${NC} $*" >&2; exit 1; }

# ---------- 前置检查 ----------
[ "$(id -u)" -eq 0 ] || fail "请用 root 运行：sudo bash install.sh"
command -v curl >/dev/null 2>&1 || fail "未找到 curl，请先安装"

# ---------- 选择下载环境 ----------
echo "=============================================="
echo " Telegram Shell Bot 一键安装"
echo "=============================================="
echo "请选择你的服务器网络环境："
echo "  1) 国内环境（源码走 jsDelivr，Go 走国内镜像）"
echo "  2) 国际环境（源码走 GitHub，Go 走官方源）"
read -rp "请输入 1 或 2 [默认 1]: " ENV_CHOICE
ENV_CHOICE="${ENV_CHOICE:-1}"

TMP_ROOT=$(mktemp -d)
SRC_DIR="$TMP_ROOT/src"
mkdir -p "$SRC_DIR"

cleanup() {
  [ -n "${SRC_DIR:-}" ] && [ -d "$SRC_DIR" ] && rm -rf "$SRC_DIR"
  [ -n "${TMP_ROOT:-}" ] && [ -d "$TMP_ROOT" ] && rm -rf "$TMP_ROOT"
}
trap cleanup EXIT

# ================================================================
# 架构识别函数
# ================================================================

# 当前宿主机架构 -> Go 架构名
host_arch() {
  case "$(uname -m)" in
    x86_64|amd64)     echo "amd64" ;;
    aarch64|arm64)    echo "arm64" ;;
    armv7*|armv6*|arm) echo "arm" ;;
    i386|i486|i586|i686) echo "386" ;;
    riscv64)          echo "riscv64" ;;
    *)                echo "unknown" ;;
  esac
}

# ELF e_machine（header 偏移 18，2 字节）-> Go 架构名
machine_to_arch() {
  case "$1" in
    62)  echo "amd64" ;;   # EM_X86_64
    183) echo "arm64" ;;   # EM_AARCH64
    40)  echo "arm" ;;     # EM_ARM
    3)   echo "386" ;;     # EM_386
    243) echo "riscv64" ;; # EM_RISCV
    *)   echo "unknown" ;;
  esac
}

# 判断文件是否为 ELF
is_elf() {
  local f="$1"
  [ -s "$f" ] || return 1
  local magic
  magic=$(od -An -tx1 -N4 "$f" 2>/dev/null | tr -d ' \n')
  [ "$magic" = "7f454c46" ]
}

# 读取二进制架构（兼容大小端）
binary_arch() {
  local f="$1"
  is_elf "$f" || { echo "unknown"; return 0; }
  local data machine arch
  # EI_DATA：偏移 5，1=小端 2=大端
  data=$(od -An -tu1 -j5 -N1 "$f" 2>/dev/null | tr -d ' \n')
  machine=$(od -An -tu2 -j18 -N2 "$f" 2>/dev/null | tr -d ' \n')
  # od 按本机字节序解读；若二进制字节序与本机相反则交换高低字节
  local host_le=1
  case "$(uname -m)" in
    s390x|ppc64|mips*) host_le=0 ;;
  esac
  if { [ "$data" = "2" ] && [ "$host_le" = "1" ]; } || { [ "$data" = "1" ] && [ "$host_le" = "0" ]; }; then
    machine=$(( ((machine & 0xff) << 8) | ((machine >> 8) & 0xff) ))
  fi
  arch=$(machine_to_arch "$machine")
  echo "$arch"
}

# 判断二进制是否真的能在此机器启动（避免动态链接缺库等）
binary_runnable() {
  local f="$1"
  is_elf "$f" || return 1
  # git clone 拉下来的二进制常无执行位，补全（幂等）
  [ -x "$f" ] || chmod +x "$f" 2>/dev/null || return 1
  if command -v timeout >/dev/null 2>&1; then
    # 去掉凭据环境变量，避免程序真的连上 Telegram；正常会打印配置错误后退出
    local out rc
    set +e
    out=$(env -u TELEGRAM_BOT_TOKEN -u ALLOWED_USER_IDS timeout 3 "$f" 2>&1)
    rc=$?
    set -e
    # 126/127 = 命令存在但无法执行（格式错误/缺解释器）；动态库缺失也会有明确报错
    if [ "$rc" -eq 126 ] || [ "$rc" -eq 127 ] \
       || echo "$out" | grep -qiE 'cannot execute binary file|exec format error|error while loading shared libraries|version .* not found|required by'; then
      return 1
    fi
    # 能打印配置错误或启动日志，都说明二进制已被成功加载，判定可运行
    return 0
  fi
  return 0  # 没有 timeout 时跳过运行验证，仅凭架构判断
}

# 版本比较：$1 >= $2 返回 0
version_ge() {
  [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]
}

# ================================================================
# 下载源码
# ================================================================
SOURCE_FILES=(
  go.mod go.sum main.go config.go telegram.go
  session.go render.go bot.go audit.go .env.example
)

if [ "$ENV_CHOICE" = "1" ]; then
  BASE_URL="https://cdn.jsdelivr.net/gh/${REPO_USER}/${REPO_NAME}@${BRANCH}"
  log "使用 jsDelivr 加速下载源码：$BASE_URL"
  for f in "${SOURCE_FILES[@]}"; do
    curl -fsSL --retry 3 --max-time 90 "$BASE_URL/$f" -o "$SRC_DIR/$f" \
      || fail "下载 $f 失败，请确认仓库 ${REPO_USER}/${REPO_NAME}@${BRANCH} 存在且文件已提交"
  done
  mkdir -p "$SRC_DIR/fonts"
  curl -fsSL --retry 3 --max-time 90 "$BASE_URL/fonts/DejaVuSansMono.ttf" \
    -o "$SRC_DIR/fonts/DejaVuSansMono.ttf" || fail "下载字体文件失败"
  # 单独下载预编译二进制（下载失败不致命，后面会编译）
  log "尝试下载仓库自带的预编译二进制..."
  if curl -fsSL --retry 2 --max-time 180 "$BASE_URL/telegram-shell-bot" \
      -o "$SRC_DIR/telegram-shell-bot" && [ -s "$SRC_DIR/telegram-shell-bot" ]; then
    chmod +x "$SRC_DIR/telegram-shell-bot"
    log "预编译二进制已下载"
  else
    warn "预编译二进制下载失败，将尝试现场编译"
    rm -f "$SRC_DIR/telegram-shell-bot"
  fi
elif [ "$ENV_CHOICE" = "2" ]; then
  command -v git >/dev/null 2>&1 || fail "未找到 git，请先安装"
  log "从 GitHub 拉取源码（含仓库自带二进制）：https://github.com/${REPO_USER}/${REPO_NAME}.git"
  git clone --depth 1 --branch "$BRANCH" \
    "https://github.com/${REPO_USER}/${REPO_NAME}.git" "$SRC_DIR/repo" \
    || fail "git clone 失败，请检查网络与仓库地址"
  SRC_DIR="$SRC_DIR/repo"
  # git clone 不保留可执行位，给仓库自带二进制补上
  [ -f "$SRC_DIR/telegram-shell-bot" ] && chmod +x "$SRC_DIR/telegram-shell-bot" || true
  [ -f "$SRC_DIR/.env.example" ] || warn "仓库中未找到 .env.example，不影响安装"
else
  fail "无效选择：$ENV_CHOICE（只能是 1 或 2）"
fi

# ================================================================
# 中文字体：确保无系统字体的机器上也能正确渲染中文
# ================================================================
CJK_FONT_NAME="NotoSansMonoCJKsc-Regular.otf"
CJK_FONT_PATH="$SRC_DIR/fonts/$CJK_FONT_NAME"
mkdir -p "$SRC_DIR/fonts"

# 若仓库自带则直接用；否则按环境从 CDN 下载（约 16MB，含全部中文与等宽字面）
if [ -s "$CJK_FONT_PATH" ]; then
  log "仓库自带中文字体，跳过下载"
else
  if [ "$ENV_CHOICE" = "1" ]; then
    CJK_FONT_URLS=(
      "https://cdn.jsdelivr.net/gh/notofonts/noto-cjk@main/Sans/Mono/${CJK_FONT_NAME}"
      "https://fastly.jsdelivr.net/gh/notofonts/noto-cjk@main/Sans/Mono/${CJK_FONT_NAME}"
    )
  else
    CJK_FONT_URLS=(
      "https://raw.githubusercontent.com/notofonts/noto-cjk/main/Sans/Mono/${CJK_FONT_NAME}"
      "https://cdn.jsdelivr.net/gh/notofonts/noto-cjk@main/Sans/Mono/${CJK_FONT_NAME}"
    )
  fi
  cjk_ok=0
  for url in "${CJK_FONT_URLS[@]}"; do
    log "下载中文字体：$url"
    if curl -fsSL --retry 2 --max-time 240 "$url" -o "$CJK_FONT_PATH"; then
      # 校验：OTF 文件应 > 8MB 且能被识别为 OpenType
      size=$(stat -c %s "$CJK_FONT_PATH" 2>/dev/null || echo 0)
      magic=$(od -An -tx1 -N4 "$CJK_FONT_PATH" 2>/dev/null | tr -d ' \n')
      # OTF(CFF) 文件头为 "OTTO"(4f54544f)，TTF 为 00010000
      if [ "$size" -gt 8000000 ] && { [ "$magic" = "4f54544f" ] || [ "$magic" = "00010000" ]; }; then
        cjk_ok=1
        break
      fi
      warn "字体文件异常，尝试下一个源"
    fi
  done
  if [ "$cjk_ok" -eq 1 ]; then
    log "中文字体下载完成（$((size / 1048576)) MB）"
  else
    warn "中文字体下载失败；若系统未安装中文字体，长文本图片里的中文可能显示为方框"
    rm -f "$CJK_FONT_PATH"
  fi
fi

# ================================================================
# 策略：二进制优先，否则编译
# ================================================================
HOST_ARCH=$(host_arch)
BIN="$SRC_DIR/telegram-shell-bot"
USE_BINARY=0

if [ "$HOST_ARCH" = "unknown" ]; then
  warn "无法识别当前 CPU 架构（$(uname -m)），将尝试编译"
elif [ -s "$BIN" ]; then
  BIN_ARCH=$(binary_arch "$BIN")
  log "当前架构：$HOST_ARCH；二进制架构：$BIN_ARCH"
  if [ "$BIN_ARCH" = "$HOST_ARCH" ] && binary_runnable "$BIN"; then
    USE_BINARY=1
    log "二进制架构匹配且可运行，直接使用，跳过 Go 与编译"
  elif [ "$BIN_ARCH" = "$HOST_ARCH" ]; then
    warn "二进制架构匹配但无法运行（可能缺少动态库），改为现场编译"
  else
    warn "二进制架构与当前环境不符（$BIN_ARCH != $HOST_ARCH），改为现场编译"
  fi
else
  warn "仓库中无可用二进制，将现场编译"
fi

if [ "$USE_BINARY" -eq 1 ]; then
  cp -f "$BIN" "$TMP_ROOT/telegram-shell-bot.final"
  chmod +x "$TMP_ROOT/telegram-shell-bot.final"
else
  # ---------- 确保 Go 工具链 ----------
  GO_CMD=""
  if command -v go >/dev/null 2>&1; then
    candidate=$(command -v go)
    v=$("$candidate" version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
    if [ -n "$v" ] && version_ge "$v" "$MIN_GO_VERSION"; then
      GO_CMD="$candidate"
      log "使用系统 Go：$("$GO_CMD" version)"
    else
      warn "系统 Go 版本 ${v:-未知} 低于 $MIN_GO_VERSION，将下载新版"
    fi
  else
    warn "未检测到 Go，将自动下载安装"
  fi

  if [ -z "$GO_CMD" ]; then
    case "$HOST_ARCH" in
      amd64)   GO_ARCH="amd64" ;;
      arm64)   GO_ARCH="arm64" ;;
      arm)     GO_ARCH="armv6l" ;;
      386)     GO_ARCH="386" ;;
      riscv64) GO_ARCH="riscv64" ;;
      *)       fail "不支持自动下载 Go 的架构：$(uname -m)，请手动安装 Go ${MIN_GO_VERSION}+" ;;
    esac

    if [ "$ENV_CHOICE" = "1" ]; then
      GO_MIRRORS=(
        "https://golang.google.cn/dl/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
        "https://mirrors.aliyun.com/golang/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
        "https://mirrors.tuna.tsinghua.edu.cn/golang/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
      )
    else
      GO_MIRRORS=(
        "https://go.dev/dl/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
        "https://dl.google.com/go/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
      )
    fi

    downloaded=0
    for url in "${GO_MIRRORS[@]}"; do
      log "尝试下载 Go：$url"
      if curl -fsSL --retry 2 --max-time 300 "$url" -o "$TMP_ROOT/go.tar.gz"; then
        size=$(stat -c %s "$TMP_ROOT/go.tar.gz" 2>/dev/null || echo 0)
        if [ "$size" -gt 10000000 ] && tar -tzf "$TMP_ROOT/go.tar.gz" >/dev/null 2>&1; then
          downloaded=1
          break
        fi
        warn "下载内容异常，尝试下一个源"
      fi
    done
    [ "$downloaded" -eq 1 ] || fail "所有 Go 下载源均失败，请手动安装 Go ${MIN_GO_VERSION}+"

    mkdir -p "$TMP_ROOT/godl"
    tar -C "$TMP_ROOT/godl" -xzf "$TMP_ROOT/go.tar.gz"
    GO_CMD="$TMP_ROOT/godl/go/bin/go"
    export GOROOT="$TMP_ROOT/godl/go"
    [ -x "$GO_CMD" ] || fail "Go 解压后未找到可执行文件"
    log "Go 已就绪：$("$GO_CMD" version)"
  fi

  # ---------- 编译 ----------
  log "开始从源码编译..."
  if [ "$ENV_CHOICE" = "1" ] && [ -z "${GOPROXY:-}" ]; then
    export GOPROXY="https://goproxy.cn,direct"
  fi
  # 将本次编译的模块缓存、编译缓存、Go 配置全部隔离到临时目录，
  # 退出时由 trap cleanup 随 TMP_ROOT 一并删除，不在 $HOME 留下任何残留。
  export GOPATH="$TMP_ROOT/gopath"
  export GOMODCACHE="$TMP_ROOT/gopath/pkg/mod"
  export GOCACHE="$TMP_ROOT/gocache"
  export GOENV=off
  mkdir -p "$GOMODCACHE" "$GOCACHE"
  ( cd "$SRC_DIR" && GOTOOLCHAIN=local "$GO_CMD" build -mod=mod -o telegram-shell-bot . ) \
    || fail "编译失败，请检查源码完整性与 Go 版本"
  [ -s "$SRC_DIR/telegram-shell-bot" ] || fail "编译产物缺失"
  cp -f "$SRC_DIR/telegram-shell-bot" "$TMP_ROOT/telegram-shell-bot.final"
  chmod +x "$TMP_ROOT/telegram-shell-bot.final"
  log "编译完成"
fi

# ================================================================
# 安装文件
# ================================================================
install -d -m 755 "$INSTALL_DIR"
install -d -m 755 "$INSTALL_DIR/fonts"
install -m 755 "$TMP_ROOT/telegram-shell-bot.final" "$INSTALL_DIR/telegram-shell-bot"
if [ -f "$SRC_DIR/fonts/DejaVuSansMono.ttf" ]; then
  install -m 644 "$SRC_DIR/fonts/DejaVuSansMono.ttf" "$INSTALL_DIR/fonts/DejaVuSansMono.ttf"
fi
# 中文字体：优先安装，路径写入 .env 的 FONT_PATH
FONT_PATH_VALUE=""
if [ -s "$CJK_FONT_PATH" ]; then
  install -m 644 "$CJK_FONT_PATH" "$INSTALL_DIR/fonts/$CJK_FONT_NAME"
  FONT_PATH_VALUE="$INSTALL_DIR/fonts/$CJK_FONT_NAME"
  log "已安装中文字体：$FONT_PATH_VALUE"
elif [ -f "$INSTALL_DIR/fonts/DejaVuSansMono.ttf" ]; then
  FONT_PATH_VALUE="$INSTALL_DIR/fonts/DejaVuSansMono.ttf"
  warn "未找到中文字体，将使用 DejaVuSansMono（不含中文，图片中的中文可能显示为方框）"
fi
if [ -f "$SRC_DIR/.env.example" ]; then
  install -m 644 "$SRC_DIR/.env.example" "$INSTALL_DIR/.env.example"
fi
log "已安装到 $INSTALL_DIR"

# ---------- 创建运行用户 ----------
if id "$SERVICE_USER" >/dev/null 2>&1; then
  log "用户 $SERVICE_USER 已存在"
else
  useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
  log "已创建系统用户 $SERVICE_USER"
fi
chown -R "${SERVICE_USER}:${SERVICE_USER}" "$INSTALL_DIR"
chmod 755 "$INSTALL_DIR"

# ---------- 写入配置 ----------
echo ""
echo "请填写机器人凭据（安装后随时可修改 $INSTALL_DIR/.env）："
read -rp "Telegram Bot Token（直接回车则稍后手动填写）: " BOT_TOKEN
read -rp "允许使用的 Telegram 用户 ID，多个用逗号分隔（直接回车则稍后手动填写）: " ALLOWED_IDS

cat > "$INSTALL_DIR/.env" <<EOF
TELEGRAM_BOT_TOKEN=${BOT_TOKEN}
ALLOWED_USER_IDS=${ALLOWED_IDS}
WORKDIR=${INSTALL_DIR}
SHELL_PATH=/bin/bash
POLL_TIMEOUT=30
COMMAND_TIMEOUT=60
MAX_TEXT_CHARS=3500
MAX_SESSIONS=8
MAX_LINES_PER_IMAGE=90
FONT_PATH=${FONT_PATH_VALUE}
AUDIT_LOG_PATH=logs/commands.log
AUDIT_KEEP_DAYS=30
EOF
chown root:root "$INSTALL_DIR/.env"
chmod 600 "$INSTALL_DIR/.env"
log "配置已写入 $INSTALL_DIR/.env（权限 600）"

# ---------- 创建 systemd 单元 ----------
cat > "/etc/systemd/system/${SERVICE_NAME}.service" <<EOF
[Unit]
Description=Telegram Shell Bot
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
WorkingDirectory=${INSTALL_DIR}
EnvironmentFile=${INSTALL_DIR}/.env
ExecStart=${INSTALL_DIR}/telegram-shell-bot
Restart=always
RestartSec=5
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable "$SERVICE_NAME" >/dev/null 2>&1 || true
log "systemd 单元已创建：/etc/systemd/system/${SERVICE_NAME}.service"

# ---------- 启动 ----------
if [ -z "$BOT_TOKEN" ] || [ -z "$ALLOWED_IDS" ]; then
  warn "Token 或用户 ID 为空，服务未启动。请编辑 $INSTALL_DIR/.env 后执行："
  warn "  systemctl start $SERVICE_NAME"
else
  systemctl restart "$SERVICE_NAME"
  log "服务已启动"
fi

echo ""
echo "=============================================="
log "安装完成"
echo "查看状态：systemctl status $SERVICE_NAME"
echo "查看日志：journalctl -u $SERVICE_NAME -f"
echo "=============================================="
