#!/usr/bin/env sh
set -eu

# Dagami AI Free — удаление пользовательской установки Linux.

BIN_DIR="${XDG_BIN_HOME:-$HOME/.local/bin}"
APPS_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/applications"
ICONS_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/64x64/apps"
STATE_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/WebAIFreeAPI"

PURGE=0
for arg in "$@"; do
  case "$arg" in
    --purge) PURGE=1 ;;
    -h|--help)
      echo "Использование: ./uninstall-linux.sh [--purge]"
      echo "  --purge  Также удалить локальные настройки и изолированные профили ($STATE_DIR)."
      exit 0
      ;;
  esac
done

rm -f "$BIN_DIR/DagamiAIFree" "$BIN_DIR/DagamiAIFreeRecovery" "$BIN_DIR/WebAIFreeAPI" "$BIN_DIR/WebAIFreeAPIRecovery"
rm -f "$APPS_DIR/dagami-ai-free.desktop" "$APPS_DIR/dagami-ai-free-recovery.desktop" "$APPS_DIR/webaifreeapi.desktop" "$APPS_DIR/webaifreeapi-recovery.desktop"
rm -f "$ICONS_DIR/dagami-ai-free.png" "$ICONS_DIR/webaifreeapi.png"

if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "$APPS_DIR" >/dev/null 2>&1 || true
fi

if [ "$PURGE" -eq 1 ] && [ -d "$STATE_DIR" ]; then
  rm -rf "$STATE_DIR"
  echo "Удалены настройки и профили: $STATE_DIR"
fi

echo "Dagami AI Free удалён из $BIN_DIR."
