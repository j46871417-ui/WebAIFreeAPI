#!/usr/bin/env sh
set -eu

# Dagami AI Free v2 — пользовательский установщик для Linux (без root для самого приложения).
# Поддерживает ALT Linux (pkexec apt-get / su -), Debian/Ubuntu/Astra, Fedora/RED OS и Arch.

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN_DIR="${XDG_BIN_HOME:-$HOME/.local/bin}"
APPS_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/applications"
ICONS_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/64x64/apps"

INSTALL_DEPS=0
for arg in "$@"; do
  case "$arg" in
    --install-deps) INSTALL_DEPS=1 ;;
    -h|--help)
      cat <<'EOF'
Использование: ./install-linux.sh [--install-deps]

Без флагов устанавливает Dagami AI Free в домашний каталог пользователя (~/.local/bin)
и создаёт ярлыки в меню приложений (права root не требуются).

Флаги:
  --install-deps   Установить недостающие системные зависимости (GTK 3 и libsecret-tools).
                   На ALT Linux используется pkexec apt-get update && pkexec apt-get install
                   (или подсказка для su -, если pkexec недоступен).
EOF
      exit 0
      ;;
  esac
done

if [ ! -f "$SCRIPT_DIR/DagamiAIFree" ]; then
  echo "Ошибка: рядом со скриптом не найден бинарный файл DagamiAIFree." >&2
  exit 1
fi

detect_distro() {
  if [ -f /etc/altlinux-release ]; then
    echo "altlinux"
    return
  fi
  if [ -f /etc/os-release ]; then
    # shellcheck disable=SC1091
    . /etc/os-release
    case "${ID:-}" in
      altlinux|alt*) echo "altlinux"; return ;;
      debian|ubuntu|linuxmint|pop|astra) echo "debian"; return ;;
      fedora|rhel|centos|rocky|almalinux|redos) echo "fedora"; return ;;
      arch|manjaro|endeavouros) echo "arch"; return ;;
    esac
    case "${ID_LIKE:-}" in
      *alt*) echo "altlinux"; return ;;
      *debian*|*ubuntu*) echo "debian"; return ;;
      *fedora*|*rhel*) echo "fedora"; return ;;
      *arch*) echo "arch"; return ;;
    esac
  fi
  echo "unknown"
}

has_gtk3() {
  if command -v ldconfig >/dev/null 2>&1; then
    ldconfig -p 2>/dev/null | grep -q 'libgtk-3\.so\.0' && return 0
  fi
  for p in /usr/lib64/libgtk-3.so.0 /usr/lib/libgtk-3.so.0 /usr/lib/x86_64-linux-gnu/libgtk-3.so.0 /usr/lib/aarch64-linux-gnu/libgtk-3.so.0; do
    [ -e "$p" ] && return 0
  done
  return 1
}

has_chromium_browser() {
  for b in brave-browser brave google-chrome google-chrome-stable chromium chromium-browser chromium-gost yandex-browser yandex-browser-stable vivaldi microsoft-edge; do
    command -v "$b" >/dev/null 2>&1 && return 0
  done
  return 1
}

DISTRO=$(detect_distro)
echo "==> Установка Dagami AI Free в $BIN_DIR (дистрибутив: $DISTRO)"

mkdir -p "$BIN_DIR" "$APPS_DIR" "$ICONS_DIR"
cp "$SCRIPT_DIR/DagamiAIFree" "$BIN_DIR/DagamiAIFree"
chmod 755 "$BIN_DIR/DagamiAIFree"

if [ -f "$SCRIPT_DIR/DagamiAIFreeRecovery" ]; then
  cp "$SCRIPT_DIR/DagamiAIFreeRecovery" "$BIN_DIR/DagamiAIFreeRecovery"
else
  cp "$SCRIPT_DIR/DagamiAIFree" "$BIN_DIR/DagamiAIFreeRecovery"
fi
chmod 755 "$BIN_DIR/DagamiAIFreeRecovery"

if [ -f "$SCRIPT_DIR/dagami-ai-free.png" ]; then
  cp "$SCRIPT_DIR/dagami-ai-free.png" "$ICONS_DIR/dagami-ai-free.png"
  chmod 644 "$ICONS_DIR/dagami-ai-free.png"
fi

cat > "$APPS_DIR/dagami-ai-free.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=Dagami AI Free
Comment=Нативный локальный AI-шлюз OpenAI/Anthropic (без Node.js и Playwright)
Exec=$BIN_DIR/DagamiAIFree
Icon=dagami-ai-free
Terminal=false
Categories=Network;Development;Utility;
StartupNotify=true
EOF

cat > "$APPS_DIR/dagami-ai-free-recovery.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=Dagami AI Free Recovery
Comment=Оффлайн-восстановление конфигурации и профилей Dagami AI Free
Exec=$BIN_DIR/DagamiAIFreeRecovery --recover
Icon=dagami-ai-free
Terminal=false
Categories=System;Utility;
StartupNotify=true
EOF

if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "$APPS_DIR" >/dev/null 2>&1 || true
fi

MISSING_GTK=0
MISSING_SECRET=0
MISSING_BROWSER=0
has_gtk3 || MISSING_GTK=1
command -v secret-tool >/dev/null 2>&1 || MISSING_SECRET=1
has_chromium_browser || MISSING_BROWSER=1

print_alt_hint() {
  PKGS="$1"
  echo ""
  echo "Для ALT Linux (Альт Линукс) sudo обычно не используется — ставьте через pkexec apt-get или su -:"
  echo "  pkexec apt-get update && pkexec apt-get install -y $PKGS"
  echo "Либо напрямую под root через su -:"
  echo "  su - -c 'apt-get update && apt-get install -y $PKGS'"
}

if [ "$MISSING_GTK" -eq 1 ] || [ "$MISSING_SECRET" -eq 1 ]; then
  echo ""
  echo "Обнаружены недостающие системные пакеты:"
  [ "$MISSING_GTK" -eq 1 ] && echo "  - GTK 3 (libgtk-3.so.0) — нужен для графического окна"
  [ "$MISSING_SECRET" -eq 1 ] && echo "  - secret-tool (Secret Service) — нужен для шифрованного хранилища ключей и сессий"

  case "$DISTRO" in
    altlinux)
      PKGS=""
      [ "$MISSING_GTK" -eq 1 ] && PKGS="$PKGS libgtk+3"
      [ "$MISSING_SECRET" -eq 1 ] && PKGS="$PKGS libsecret-tools"
      PKGS=$(echo "$PKGS" | xargs)
      if [ "$INSTALL_DEPS" -eq 1 ]; then
        if command -v pkexec >/dev/null 2>&1; then
          echo "==> ALT Linux: запуск pkexec apt-get update && pkexec apt-get install -y $PKGS"
          pkexec apt-get update && pkexec apt-get install -y $PKGS
        else
          echo "pkexec не найден в текущей сессии."
          print_alt_hint "$PKGS"
        fi
      else
        print_alt_hint "$PKGS"
      fi
      ;;
    debian)
      PKGS=""
      [ "$MISSING_GTK" -eq 1 ] && PKGS="$PKGS libgtk-3-0"
      [ "$MISSING_SECRET" -eq 1 ] && PKGS="$PKGS libsecret-tools"
      PKGS=$(echo "$PKGS" | xargs)
      if [ "$INSTALL_DEPS" -eq 1 ]; then
        if command -v pkexec >/dev/null 2>&1 && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
          pkexec apt-get update && pkexec apt-get install -y $PKGS
        elif command -v sudo >/dev/null 2>&1; then
          sudo apt-get update && sudo apt-get install -y $PKGS
        else
          su - -c "apt-get update && apt-get install -y $PKGS"
        fi
      else
        echo "Команда установки (Debian/Ubuntu/Astra): sudo apt-get update && sudo apt-get install -y $PKGS"
      fi
      ;;
    fedora)
      PKGS=""
      [ "$MISSING_GTK" -eq 1 ] && PKGS="$PKGS gtk3"
      [ "$MISSING_SECRET" -eq 1 ] && PKGS="$PKGS libsecret"
      PKGS=$(echo "$PKGS" | xargs)
      if [ "$INSTALL_DEPS" -eq 1 ]; then
        if command -v pkexec >/dev/null 2>&1 && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
          pkexec dnf install -y $PKGS
        elif command -v sudo >/dev/null 2>&1; then
          sudo dnf install -y $PKGS
        else
          su - -c "dnf install -y $PKGS"
        fi
      else
        echo "Команда установки (Fedora/РЕД ОС): sudo dnf install -y $PKGS"
      fi
      ;;
    arch)
      PKGS=""
      [ "$MISSING_GTK" -eq 1 ] && PKGS="$PKGS gtk3"
      [ "$MISSING_SECRET" -eq 1 ] && PKGS="$PKGS libsecret"
      PKGS=$(echo "$PKGS" | xargs)
      if [ "$INSTALL_DEPS" -eq 1 ]; then
        if command -v pkexec >/dev/null 2>&1 && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
          pkexec pacman -Sy --noconfirm $PKGS
        elif command -v sudo >/dev/null 2>&1; then
          sudo pacman -Sy --noconfirm $PKGS
        else
          su - -c "pacman -Sy --noconfirm $PKGS"
        fi
      else
        echo "Команда установки (Arch): sudo pacman -Sy --noconfirm $PKGS"
      fi
      ;;
    *)
      echo "Установите пакеты GTK 3 (libgtk-3.so.0) и libsecret (secret-tool) через пакетный менеджер вашего дистрибутива."
      ;;
  esac
fi

if [ "$MISSING_BROWSER" -eq 1 ]; then
  echo ""
  echo "Внимание: не найден совместимый Chromium-браузер (Chromium, Chromium-Gost, Yandex Browser, Brave, Chrome, Edge)."
  if [ "$DISTRO" = "altlinux" ]; then
    echo "Для ALT Linux установите Chromium:"
    echo "  pkexec apt-get update && pkexec apt-get install -y chromium"
    echo "или под root через su -:"
    echo "  su - -c 'apt-get update && apt-get install -y chromium'"
  fi
fi

echo ""
echo "Готово! Запускайте Dagami AI Free из меню приложений или командой:"
echo "  $BIN_DIR/DagamiAIFree"
echo "Проверка системы: $BIN_DIR/DagamiAIFree --doctor"
