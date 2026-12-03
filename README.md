# Dagami AI Free (v2.0.0 Alpha)

> Ранее проект назывался **WebAIFreeAPI**.

Нативный локальный прокси и шлюз **OpenAI / Anthropic / Responses API** для веб-чатов ИИ (DeepSeek, Qwen, ChatGPT, Claude, Gemini, Grok, Mistral) — **полностью без Node.js, npm, Playwright, Python и WebView2**, построенный по архитектуре [Dagami-Agent-Proxy](https://github.com/j46871417-ui/Dagami-Agent-Proxy).

---

## Ключевые особенности v2

- **Ноль внешних рантаймов и скрытых скачиваний:**
  - Ядро: чистый статический Go (`CGO_ENABLED=0`), всего 2 аудированные зависимости без транзитивных пакетов (`purego` для GTK 3 / AppKit и `wazero` для WASM PoW DeepSeek).
  - Windows UI: нативный `.NET Framework 4.x` WinForms/FluentUI (`csc.exe`, 0 NuGet, 0 WebView2, системная тёмная/светлая тема DWM/UxTheme).
  - Linux UI: нативный GTK 3 через `purego` без CGO, поддержка Chromium, Chromium-Gost, Yandex Browser, Brave, Chrome, Vivaldi и Edge.
  - Браузерные провайдеры: прямой stealth CDP по WebSocket к уже установленному системному браузеру в изолированном профиле приложения (`profiles/<провайдер>/<браузер>`), без `Runtime.enable`.
- **Изоляция, безопасность и совместимость с Dagami-Agent-Proxy:**
  - Разделённые плоскости: публичный AI API (`/v1/models`, `/v1/chat/completions`, `/v1/responses`, `/v1/messages`) и изолированный Control API (`127.0.0.1` + проверка владельца сокета ОС + per-process токен через `stdin` + запрет `0.0.0.0` без API-ключа).
  - Кооперативный прокси-мост автоматически уважает системный PAC `Dagami-Agent-Proxy` и безопасно переключает на `DIRECT` только отдельные хосты, которые upstream-прокси отклонил с `403/502` (например, `accounts.google.ru` при Google OAuth).
  - Секреты (куки, токены, API-ключи) шифруются средствами ОС (Windows DPAPI / Linux Secret Service / macOS Keychain), а журналы автоматически редактируются.

---

## Установка и запуск: Windows

1. Скачайте архив **`DagamiAIFree-v2.0.0-alpha.1-windows.zip`** со страницы Releases и распакуйте в любую папку (например, `C:\Tools\DagamiAIFree`).
2. Убедитесь, что рядом в одной папке лежат `DagamiAIFree.exe` и `webaifree-core.exe`.
3. Запустите **`DagamiAIFree.exe`** (права администратора не требуются; `.NET Framework 4.x` уже встроен в Windows 10/11).
4. На вкладке **Провайдеры** нажмите **«Войти через браузер»**, завершите вход в окне вашего системного браузера, затем нажмите **«Проверить ответ»**.
5. Для аварийного восстановления или чистого удаления используйте `DagamiAIFreeRecovery.exe` / `DagamiAIFreeUninstall.exe`.

---

## Установка и запуск: Linux

Скачайте **`DagamiAIFree-v2.0.0-alpha.1-linux-amd64.zip`** (или `linux-arm64.zip` для ARM64) и распакуйте:

```sh
unzip DagamiAIFree-v2.0.0-alpha.1-linux-amd64.zip -d DagamiAIFree
cd DagamiAIFree
chmod +x DagamiAIFree DagamiAIFreeRecovery install-linux.sh uninstall-linux.sh
```

### Быстрая установка в профиль пользователя (без root)

```sh
./install-linux.sh
```

Скрипт установит `DagamiAIFree` и `DagamiAIFreeRecovery` в `~/.local/bin`, создаст ярлыки в меню приложений и проверит наличие GTK 3 (`libgtk-3.so.0`), `secret-tool` и браузера на базе Chromium. Для удаления выполните `./uninstall-linux.sh` (или `./uninstall-linux.sh --purge`).

---

### Особенности для Альт Линукс (ALT Linux p10 / p11 / Sisyphus / Simply Linux)

В **ALT Linux** по умолчанию не используется `sudo` и применяется **`apt-get`** (APT-RPM), а не `apt`. Повышение прав выполняется через **`pkexec`** или прямой вход под root через **`su -`**.

1. **Автоматическая установка зависимостей и ярлыков:**
   ```sh
   ./install-linux.sh --install-deps
   ```
   Скрипт сам распознает ALT Linux (`/etc/altlinux-release` / `ID=altlinux`) и вызовет:
   ```sh
   pkexec apt-get update && pkexec apt-get install -y libgtk+3 libsecret-tools
   ```
2. **Если работаете без `pkexec` (через `su -`):**
   ```sh
   su -
   apt-get update
   apt-get install -y libgtk+3 libsecret-tools
   # При необходимости установите Chromium (поддерживаются также Chromium-Gost и Яндекс Браузер):
   apt-get install -y chromium
   exit
   ```
3. **Запуск и проверка:**
   ```sh
   ~/.local/bin/DagamiAIFree --doctor
   ~/.local/bin/DagamiAIFree
   ```

---

### Другие дистрибутивы Linux (если не хватает GTK 3 или `secret-tool`)

- **Ubuntu / Debian / Linux Mint / Astra Linux:**
  ```sh
  sudo apt-get update && sudo apt-get install -y libgtk-3-0 libsecret-tools
  ```
- **Fedora / РЕД ОС / RHEL:**
  ```sh
  sudo dnf install -y gtk3 libsecret
  ```
- **Arch Linux / Manjaro:**
  ```sh
  sudo pacman -Sy --noconfirm gtk3 libsecret
  ```

---

## Подключение клиентов (OpenAI / Anthropic / Responses API)

По умолчанию локальный API слушает `http://127.0.0.1:4317/v1` (API-ключ доступен на вкладке **API и ключи**):

- `GET  /v1/models`
- `POST /v1/chat/completions` (OpenAI Chat Completions + streaming + tool calls)
- `POST /v1/responses` (OpenAI Responses API)
- `POST /v1/messages` (Anthropic Messages API)

---

## Сборка из исходников и проверка

Требуется Go 1.24+ (на Windows также штатный `.NET Framework 4.x` `csc.exe`):

```sh
# Проверка гигиены staged-индекса
go run ./cmd/webaifree-build audit

# Юнит- и интеграционные тесты Go
CGO_ENABLED=0 go test ./...

# Полная сборка под все платформы, нативные UI/Security-тесты Windows и упаковка ZIP + SHA256SUMS
go run ./cmd/webaifree-build -target all -test -windows-native -native-checks -source
```
