#!/usr/bin/env bash
# Telegram Shell Bot 一键安装脚本
# 用法：sudo bash install.sh
set -euo pipefail

REPO_USER="comdotwww"
REPO_NAME="telegram-shell-bot"
BRANCH="master"
INSTALL_DIR="/opt/telegram-shell-bot"
SERVICE_NAME="telegram-shell-bot"
SERVICE_USER="root"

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
command -v go >/dev/null 2>&1 || fail "未找到 Go 工具链，请安装 Go 1.21 或更高版本"
GO_MAJOR=$(go version | awk '{print $3}' | sed 's/^go//' | cut -d. -f1)
[ "${GO_MAJOR:-0}" -ge 1 ] || fail "Go 版本过低，需要 1.21+"

# ---------- 选择下载环境 ----------
echo "=============================================="
echo " Telegram Shell Bot 一键安装"
echo "=============================================="
echo "请选择你的服务器网络环境："
echo "  1) 国内环境（通过 jsDelivr CDN 加速拉取源码）"
echo "  2) 国际环境（直接从 GitHub 拉取源码）"
read -rp "请输入 1 或 2 [默认 1]: " ENV_CHOICE
ENV_CHOICE="${ENV_CHOICE:-1}"

SRC_DIR=""
cleanup() {
  [ -n "$SRC_DIR" ] && [ -d "$SRC_DIR" ] && rm -rf "$SRC_DIR"
}
trap cleanup EXIT

TMP_ROOT=$(mktemp -d)
SRC_DIR="$TMP_ROOT/src"
mkdir -p "$SRC_DIR"

SOURCE_FILES=(
  go.mod go.sum main.go config.go telegram.go
  session.go render.go bot.go audit.go .env.example
)

if [ "$ENV_CHOICE" = "1" ]; then
  BASE_URL="https://cdn.jsdelivr.net/gh/${REPO_USER}/${REPO_NAME}@${BRANCH}"
  # 国内环境同时使用国内 Go 模块代理，避免 go build 卡住
  export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
  log "使用 jsDelivr 加速下载源码：$BASE_URL"
  for f in "${SOURCE_FILES[@]}"; do
    curl -fsSL --retry 3 --max-time 60 "$BASE_URL/$f" -o "$SRC_DIR/$f" \
      || fail "下载 $f 失败，请确认仓库 ${REPO_USER}/${REPO_NAME}@${BRANCH} 存在且文件已提交"
  done
  mkdir -p "$SRC_DIR/fonts"
  curl -fsSL --retry 3 --max-time 60 "$BASE_URL/fonts/DejaVuSansMono.ttf" \
    -o "$SRC_DIR/fonts/DejaVuSansMono.ttf" \
    || fail "下载字体文件失败"
elif [ "$ENV_CHOICE" = "2" ]; then
  command -v git >/dev/null 2>&1 || fail "未找到 git，请先安装"
  log "从 GitHub 拉取源码：https://github.com/${REPO_USER}/${REPO_NAME}.git"
  git clone --depth 1 --branch "$BRANCH" \
    "https://github.com/${REPO_USER}/${REPO_NAME}.git" "$SRC_DIR/repo" \
    || fail "git clone 失败，请检查网络与仓库地址"
  SRC_DIR="$SRC_DIR/repo"
else
  fail "无效选择：$ENV_CHOICE（只能是 1 或 2）"
fi

# ---------- 编译 ----------
log "开始编译..."
( cd "$SRC_DIR" && GOTOOLCHAIN=local go build -mod=mod -o telegram-shell-bot . ) \
  || fail "编译失败，请确认服务器 Go 版本 >= 1.21 且源码完整"
[ -f "$SRC_DIR/telegram-shell-bot" ] || fail "编译产物缺失"
log "编译完成"

# ---------- 安装文件 ----------
install -d -m 755 "$INSTALL_DIR"
install -d -m 755 "$INSTALL_DIR/fonts"
install -m 755 "$SRC_DIR/telegram-shell-bot" "$INSTALL_DIR/telegram-shell-bot"
if [ -f "$SRC_DIR/fonts/DejaVuSansMono.ttf" ]; then
  install -m 644 "$SRC_DIR/fonts/DejaVuSansMono.ttf" "$INSTALL_DIR/fonts/DejaVuSansMono.ttf"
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
echo "请填写机器人凭据（可在 /etc/systemd/system 安装后随时修改 $INSTALL_DIR/.env）："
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
