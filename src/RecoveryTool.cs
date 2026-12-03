using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Text;
using System.Text.RegularExpressions;
using System.Web.Script.Serialization;
using System.Windows.Forms;

namespace WebAIFreeNative {

    public sealed class UninstallFile {
        public string Path { get; set; }
        public string Sha256 { get; set; }
    }

    public sealed class UninstallPlan {
        public string Directory { get; set; }
        public List<UninstallFile> Files { get; set; }
        public int ParentId { get; set; }
        public long ParentStartTicks { get; set; }
    }

    // Standalone offline recovery and SHA-256-verified self-uninstaller.
    public static class RecoveryTool {
        private static readonly string[] OwnedBinaries = {
            "DagamiAIFree.exe",
            "DagamiAIFreeRecovery.exe",
            "DagamiAIFreeUninstall.exe",
            "WebAIFreeAPI.exe",
            "WebAIFreeAPIRecovery.exe",
            "WebAIFreeAPIUninstall.exe",
            "webaifree-core.exe"
        };

        public static bool IsRecoveryCommand(string image, string[] args) {
            if (args != null && args.Length > 0) {
                string first = args[0];
                if (first == "--recover" || first == "--uninstall") return true;
            }
            if (!string.IsNullOrEmpty(image)) {
                return image.Equals("DagamiAIFreeRecovery", StringComparison.OrdinalIgnoreCase) ||
                       image.Equals("DagamiAIFreeUninstall", StringComparison.OrdinalIgnoreCase) ||
                       image.Equals("WebAIFreeAPIRecovery", StringComparison.OrdinalIgnoreCase) ||
                       image.Equals("WebAIFreeAPIUninstall", StringComparison.OrdinalIgnoreCase);
            }
            return false;
        }

        public static string RunLocalRecovery(bool resetSettings, bool cleanLocks, bool clearProfiles) {
            var completed = new List<string>();
            var errors = new List<string>();
            string dataDir = Brand.DataDir;

            try {
                string settingsPath = Path.Combine(dataDir, "settings.json");
                if (File.Exists(settingsPath)) {
                    bool corrupt = false;
                    try {
                        new JavaScriptSerializer().DeserializeObject(File.ReadAllText(settingsPath, Encoding.UTF8));
                    } catch {
                        corrupt = true;
                    }
                    if (corrupt || resetSettings) {
                        string backup = settingsPath + ".corrupt." + DateTimeOffset.UtcNow.ToUnixTimeSeconds();
                        File.Copy(settingsPath, backup, true);
                        File.Delete(settingsPath);
                        completed.Add("✓ Настройки сброшены (копия: " + Path.GetFileName(backup) + ")");
                    }
                }
            } catch (Exception ex) {
                errors.Add("Настройки: " + Logger.Redact(ex.Message));
            }

            string profilesRoot = Path.Combine(dataDir, "profiles");
            if (cleanLocks && Directory.Exists(profilesRoot)) {
                int removed = 0;
                try {
                    foreach (string dir in Directory.GetDirectories(profilesRoot)) {
                        foreach (string name in new[] { "SingletonLock", "SingletonCookie", "SingletonSocket", "lockfile" }) {
                            string lp = Path.Combine(dir, name);
                            if (File.Exists(lp)) {
                                try { File.Delete(lp); removed++; } catch { }
                            }
                        }
                    }
                    completed.Add("✓ Очищено lock-файлов браузера: " + removed);
                } catch (Exception ex) {
                    errors.Add("Lock-файлы: " + Logger.Redact(ex.Message));
                }
            }

            if (clearProfiles && Directory.Exists(profilesRoot)) {
                try {
                    Directory.Delete(profilesRoot, true);
                    completed.Add("✓ Удалены профили браузера приложения");
                } catch (Exception ex) {
                    errors.Add("Профили: " + Logger.Redact(ex.Message));
                }
            }

            try {
                if (NativeStartup.Current.IsEnabled()) {
                    NativeStartup.Current.SetEnabled(false);
                    completed.Add("✓ Автозапуск отключён");
                }
            } catch (Exception ex) {
                errors.Add("Автозапуск: " + Logger.Redact(ex.Message));
            }

            if (completed.Count == 0 && errors.Count == 0) {
                completed.Add("✓ Повреждений и блокировок не обнаружено.");
            }
            var sb = new StringBuilder();
            sb.AppendLine(errors.Count == 0 ? "Восстановление завершено успешно." : "Восстановление завершено с предупреждениями.");
            sb.AppendLine();
            for (int i = 0; i < completed.Count; i++) sb.AppendLine(completed[i]);
            if (errors.Count > 0) {
                sb.AppendLine();
                sb.AppendLine("Ошибки:");
                for (int i = 0; i < errors.Count; i++) sb.AppendLine("• " + errors[i]);
            }
            return sb.ToString();
        }

        public static UninstallPlan CreateUninstallPlan(string executablePath) {
            string dir = Path.GetDirectoryName(Path.GetFullPath(executablePath));
            var proc = Process.GetCurrentProcess();
            var plan = new UninstallPlan {
                Directory = dir,
                Files = new List<UninstallFile>(),
                ParentId = proc.Id,
                ParentStartTicks = proc.StartTime.ToUniversalTime().Ticks
            };
            for (int i = 0; i < OwnedBinaries.Length; i++) {
                string p = Path.Combine(dir, OwnedBinaries[i]);
                if (!File.Exists(p)) continue;
                plan.Files.Add(new UninstallFile {
                    Path = p,
                    Sha256 = NativeUpdates.FileSha256Hex(p)
                });
            }
            ValidatePlan(plan);
            return plan;
        }

        public static void ValidatePlan(UninstallPlan plan) {
            if (plan == null || plan.Files == null || plan.Files.Count == 0 || plan.Files.Count > OwnedBinaries.Length || plan.ParentId <= 0) {
                throw new InvalidDataException("Некорректный план удаления.");
            }
            string root = Path.GetFullPath(plan.Directory).TrimEnd(Path.DirectorySeparatorChar);
            var unique = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
            for (int i = 0; i < plan.Files.Count; i++) {
                UninstallFile f = plan.Files[i];
                string full = Path.GetFullPath(f.Path);
                if (!string.Equals(Path.GetDirectoryName(full), root, StringComparison.OrdinalIgnoreCase)) {
                    throw new InvalidDataException("Посторонний путь в плане удаления.");
                }
                string fileName = Path.GetFileName(full);
                if (!Array.Exists(OwnedBinaries, delegate(string n) { return n.Equals(fileName, StringComparison.OrdinalIgnoreCase); })) {
                    throw new InvalidDataException("Посторонний файл в плане удаления: " + fileName);
                }
                if (!unique.Add(full) || !Regex.IsMatch(f.Sha256 ?? "", @"\A[a-f0-9]{64}\z")) {
                    throw new InvalidDataException("Неверный SHA-256 или дубликат в плане удаления.");
                }
            }
        }

        public static void RunForm(bool uninstall) {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            using (var form = new RecoveryForm(uninstall)) {
                Application.Run(form);
            }
        }
    }

    internal sealed class RecoveryForm : Form {
        private readonly TextBox _reportBox;
        private readonly CheckBox _resetSettings;
        private readonly CheckBox _clearProfiles;

        public RecoveryForm(bool uninstall) {
            Text = Brand.Name + " — " + (uninstall ? "Удаление" : "Восстановление");
            Icon = Brand.LoadIcon();
            ClientSize = new Size(560, 380);
            FormBorderStyle = FormBorderStyle.FixedDialog;
            MaximizeBox = false;
            StartPosition = FormStartPosition.CenterScreen;
            Font = new Font("Segoe UI", 9.5f);

            var layout = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 4, Padding = new Padding(16) };
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute, 48));
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute, 54));
            layout.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute, 44));
            Controls.Add(layout);

            var title = new Label {
                Text = "Автономное восстановление работает без запуска сервера и ключей.\r\nПовреждённая конфигурация сохраняется в резервную копию.",
                Dock = DockStyle.Fill
            };
            layout.Controls.Add(title, 0, 0);

            var opts = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.TopDown };
            _resetSettings = new CheckBox { Text = "Сбросить настройки на безопасные значения", AutoSize = true, Checked = uninstall };
            _clearProfiles = new CheckBox { Text = "Удалить профили браузеров Dagami AI Free", AutoSize = true, Checked = uninstall };
            opts.Controls.Add(_resetSettings);
            opts.Controls.Add(_clearProfiles);
            layout.Controls.Add(opts, 0, 1);

            _reportBox = new TextBox {
                Dock = DockStyle.Fill,
                Multiline = true,
                ReadOnly = true,
                ScrollBars = ScrollBars.Vertical,
                Text = "Нажмите «Выполнить восстановление», чтобы очистить блокировки и проверить конфигурацию."
            };
            layout.Controls.Add(_reportBox, 0, 2);

            var buttons = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.RightToLeft };
            var closeBtn = new Button { Text = "Закрыть", Width = 100, Height = 32 };
            closeBtn.Click += delegate { Close(); };
            var runBtn = new Button { Text = "Выполнить восстановление", Width = 200, Height = 32 };
            runBtn.Click += delegate {
                _reportBox.Text = RecoveryTool.RunLocalRecovery(_resetSettings.Checked, true, _clearProfiles.Checked);
            };
            buttons.Controls.Add(closeBtn);
            buttons.Controls.Add(runBtn);
            layout.Controls.Add(buttons, 0, 3);
        }
    }
}
