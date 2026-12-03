package desktop

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"webaifree.local/v2/internal/api"
	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/providers"
	"webaifree.local/v2/internal/security"
)

type button struct {
	label string
	click func(int, []string)
}

type field struct {
	label, value string
	secret       bool
}

func (f field) private() bool {
	return f.secret
}

type view struct {
	title, detail, report string
	items                 []string
	selected              int
	fields                []field
	nav, actions          []button
}

type window interface {
	show(view)
	post(func())
}

type desktop struct {
	window
	ctrl         *api.Controller
	ctx          context.Context
	page         string
	status       string
	preview      bool
	recoveryDir  string
	selectedProv int
	chatOutput   string
}

// Run opens the cross-platform native desktop window in-process.
func Run(ctrl *api.Controller, page string, preview bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if ctrl != nil {
		defer ctrl.SetChangeCallback(nil)
	}
	return runWindow(func(w window) {
		d := &desktop{window: w, ctrl: ctrl, ctx: ctx, page: page, preview: preview}
		if ctrl != nil {
			ctrl.SetChangeCallback(func() {
				w.post(func() { d.render() })
			})
		}
		d.render()
	})
}

// RunRecovery opens standalone offline recovery mode without requiring valid config.
func RunRecovery(stateDir string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	return runWindow(func(w window) {
		d := &desktop{window: w, ctx: ctx, page: "recovery", recoveryDir: stateDir}
		d.recovery()
	})
}

func action(label string, click func()) button {
	return button{label: label, click: func(int, []string) { click() }}
}

func (d *desktop) showPage(v view) {
	pages := []struct{ id, label string }{
		{"providers", "Провайдеры"},
		{"chat", "Чат / Проверка"},
		{"api", "API и ключи"},
		{"journal", "Журнал"},
		{"recovery", "Восстановление"},
	}
	for _, entry := range pages {
		if d.ctrl == nil && entry.id != "recovery" {
			continue
		}
		pid := entry.id
		v.nav = append(v.nav, action(entry.label, func() {
			d.page, d.status = pid, ""
			d.render()
		}))
	}
	if d.preview {
		v.detail = "Предпросмотр · " + v.detail
	}
	if d.status != "" {
		v.detail = d.status
	}
	d.show(v)
}

func (d *desktop) run(label string, op func() (string, error)) {
	if d.preview {
		d.status = "Операция отключена в режиме предпросмотра"
		d.render()
		return
	}
	d.show(view{title: label, detail: "Выполняется…"})
	go func() {
		res, err := op()
		if d.ctx.Err() != nil {
			return
		}
		d.post(func() {
			d.status = ""
			if err != nil {
				d.report(label, security.Redact(err.Error()))
			} else if res != "" {
				d.report(label, res)
			} else {
				d.render()
			}
		})
	}()
}

func (d *desktop) report(title, text string) {
	d.showPage(view{title: title, report: text, actions: []button{action("Назад", d.render)}})
}

func (d *desktop) render() {
	if d.ctrl == nil || d.page == "recovery" {
		d.recovery()
		return
	}
	snap := d.ctrl.Snapshot()
	switch d.page {
	case "chat":
		d.chatPage(snap)
	case "api":
		d.apiPage(snap)
	case "journal":
		d.journalPage(snap)
	default:
		d.page = "providers"
		d.providersPage(snap)
	}
}

func (d *desktop) providersPage(snap api.ControllerSnapshot) {
	items := make([]string, 0, len(snap.Providers))
	for _, p := range snap.Providers {
		items = append(items, fmt.Sprintf("%s (%s) — %s", p.Label, p.Host, p.StatusLabel))
	}
	if d.selectedProv < 0 || d.selectedProv >= len(snap.Providers) {
		d.selectedProv = 0
	}
	detail := fmt.Sprintf("Браузер: %s · API: %s · Сохранённая сессия ≠ подтверждённая генерация", snap.Settings.BrowserPreference, snap.APIURL)
	if snap.LoadError != "" {
		detail = "Внимание: конфиг повреждён (" + snap.LoadError + ")"
	}
	d.showPage(view{
		title:    "Провайдеры ИИ",
		detail:   detail,
		items:    items,
		selected: d.selectedProv,
		actions: []button{
			{label: "Войти через браузер", click: func(idx int, _ []string) {
				if idx < 0 || idx >= len(snap.Providers) {
					return
				}
				d.selectedProv = idx
				pid := snap.Providers[idx].ID
				d.run("Вход: "+snap.Providers[idx].Label, func() (string, error) {
					ctx, cancel := context.WithTimeout(d.ctx, 5*time.Minute)
					defer cancel()
					if err := d.ctrl.LoginProvider(ctx, pid); err != nil {
						return "", err
					}
					return "Сессия сохранена в защищённом хранилище ОС (генерация ещё не проверена).", nil
				})
			}},
			{label: "Проверить ответ", click: func(idx int, _ []string) {
				if idx < 0 || idx >= len(snap.Providers) {
					return
				}
				d.selectedProv = idx
				pid := snap.Providers[idx].ID
				d.run("Проверка ответа: "+snap.Providers[idx].Label, func() (string, error) {
					ctx, cancel := context.WithTimeout(d.ctx, 2*time.Minute)
					defer cancel()
					res, err := d.ctrl.VerifyProvider(ctx, pid)
					if err != nil {
						return "", err
					}
					return "Генерация подтверждена:\n\n" + res.Text, nil
				})
			}},
			{label: "Очистить сессию", click: func(idx int, _ []string) {
				if idx < 0 || idx >= len(snap.Providers) {
					return
				}
				d.selectedProv = idx
				pid := snap.Providers[idx].ID
				d.run("Очистка: "+snap.Providers[idx].Label, func() (string, error) {
					return "Сессия удалена из хранилища ОС.", d.ctrl.LogoutProvider(pid)
				})
			}},
			action("Обновить", d.render),
		},
	})
}

func (d *desktop) chatPage(snap api.ControllerSnapshot) {
	items := make([]string, 0, len(snap.Providers))
	for _, p := range snap.Providers {
		items = append(items, fmt.Sprintf("%s · модель по умолчанию: %s", p.Label, p.DefaultModel))
	}
	if d.selectedProv < 0 || d.selectedProv >= len(snap.Providers) {
		d.selectedProv = 0
	}
	detail := "Выберите провайдера, введите запрос и отправьте"
	if d.chatOutput != "" {
		detail = "Последний ответ:\n" + d.chatOutput
	}
	d.showPage(view{
		title:    "Чат и проверка провайдеров",
		detail:   detail,
		items:    items,
		selected: d.selectedProv,
		fields: []field{
			{label: "Запрос", value: "Привет! Ответь одним предложением."},
		},
		actions: []button{
			{label: "Отправить", click: func(idx int, vals []string) {
				if idx < 0 || idx >= len(snap.Providers) || len(vals) == 0 {
					return
				}
				d.selectedProv = idx
				p := snap.Providers[idx]
				prompt := strings.TrimSpace(vals[0])
				if prompt == "" {
					d.status = "Введите непустой запрос"
					d.render()
					return
				}
				d.run("Ответ "+p.Label, func() (string, error) {
					ctx, cancel := context.WithTimeout(d.ctx, 3*time.Minute)
					defer cancel()
					res, err := d.ctrl.Providers().Complete(ctx, providers.ChatRequest{
						Provider: p.ID,
						Model:    p.DefaultModel,
						Prompt:   prompt,
					}, nil)
					if err != nil {
						return "", err
					}
					d.chatOutput = res.Text
					return res.Text, nil
				})
			}},
		},
	})
}

func (d *desktop) apiPage(snap api.ControllerSnapshot) {
	stateText := "Остановлен"
	toggleLabel := "Запустить API"
	if snap.APIRunning {
		stateText = "Работает на " + snap.APIURL
		toggleLabel = "Остановить API"
	}
	lanText := "нет"
	if snap.Settings.BindAllInterfaces {
		lanText = "да (0.0.0.0)"
	}
	d.showPage(view{
		title:  "API и ключи",
		detail: fmt.Sprintf("Статус: %s · LAN: %s", stateText, lanText),
		fields: []field{
			{label: "Порт API (1024-65535)", value: strconv.Itoa(snap.Settings.APIPort)},
			{label: "Предпочитаемый браузер (auto/brave/chrome/edge/chromium)", value: snap.Settings.BrowserPreference},
			{label: "API-ключ (хранилище ОС)", value: snap.APIKey, secret: true},
		},
		actions: []button{
			action(toggleLabel, func() {
				d.run("Управление API", func() (string, error) {
					if snap.APIRunning {
						return "", d.ctrl.StopAPI()
					}
					return "", d.ctrl.StartAPI()
				})
			}),
			{label: "Сохранить настройки", click: func(_ int, vals []string) {
				if len(vals) < 2 {
					return
				}
				port, err := strconv.Atoi(strings.TrimSpace(vals[0]))
				if err != nil {
					d.status = "Некорректный порт"
					d.render()
					return
				}
				next := snap.Settings
				next.APIPort = port
				next.BrowserPreference = strings.TrimSpace(vals[1])
				d.run("Сохранение настроек", func() (string, error) {
					return "Настройки сохранены.", d.ctrl.UpdateSettings(next)
				})
			}},
			action("Перегенерировать ключ", func() {
				d.run("Новый API-ключ", func() (string, error) {
					_, err := d.ctrl.RegenerateAPIKey()
					if err != nil {
						return "", err
					}
					return "Новый API-ключ сохранён в хранилище ОС.", nil
				})
			}),
		},
	})
}

func (d *desktop) journalPage(snap api.ControllerSnapshot) {
	lines := make([]string, 0, len(snap.Events))
	for _, ev := range snap.Events {
		lines = append(lines, fmt.Sprintf("%s [%s] %s: %s", ev.Time, ev.Level, ev.Scope, ev.Message))
	}
	d.showPage(view{
		title:  "Журнал и диагностика",
		detail: fmt.Sprintf("Записей: %d · Без Node.js / Playwright / WebView2", len(lines)),
		report: strings.Join(lines, "\n"),
		actions: []button{
			action("Обновить", d.render),
			action("Снимок --doctor", func() {
				d.report("Диагностика (--doctor)", d.ctrl.FormatDoctorJSON())
			}),
		},
	})
}

func (d *desktop) recovery() {
	dir := d.recoveryDir
	if dir == "" && d.ctrl != nil {
		dir = d.ctrl.StateDir()
	}
	if dir == "" {
		dir = portable.DefaultStateDir()
	}
	d.showPage(view{
		title:  "Аварийное восстановление",
		detail: "Работает оффлайн. Повреждённый конфиг сохраняется как резервная копия.",
		actions: []button{
			action("Восстановить конфиг и очистить lock-файлы", func() {
				var rep portable.RecoveryReport
				if d.ctrl != nil {
					rep = d.ctrl.RunRecovery(portable.RecoveryOptions{CleanLocks: true})
				} else {
					rep = portable.StandaloneRecovery(dir, portable.RecoveryOptions{CleanLocks: true})
				}
				d.report("Отчёт восстановления", strings.Join(append(rep.Completed, rep.Errors...), "\n"))
			}),
			action("Сбросить профили браузеров", func() {
				var rep portable.RecoveryReport
				if d.ctrl != nil {
					rep = d.ctrl.RunRecovery(portable.RecoveryOptions{CleanLocks: true, ClearProfiles: true})
				} else {
					rep = portable.StandaloneRecovery(dir, portable.RecoveryOptions{CleanLocks: true, ClearProfiles: true})
				}
				d.report("Сброс профилей", strings.Join(append(rep.Completed, rep.Errors...), "\n"))
			}),
		},
	})
}
