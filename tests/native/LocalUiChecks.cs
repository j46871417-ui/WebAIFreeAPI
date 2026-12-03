using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Reflection;
using System.Windows.Forms;
using WebAIFreeNative;

namespace WebAIFreeNativeChecks {

    internal static class LocalUiChecks {
        private static int _assertions;

        [STAThread]
        private static int Main() {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);

            string tempDir = Path.Combine(Path.GetTempPath(), "wafa-ui-check-" + Guid.NewGuid().ToString("N"));
            Directory.CreateDirectory(tempDir);
            Brand.FixtureDataDir = tempDir;

            try {
                AssertZeroExternalRuntimes();

                using (var form = new MainForm(null, false, true)) {
                    form.StartPosition = FormStartPosition.Manual;
                    form.Location = new Point(-30000, -30000);
                    form.ShowInTaskbar = false;
                    form.Show();
                    Application.DoEvents();

                    AssertControlIntegrity(form);

                    Size[] sizes = new Size[] { new Size(1040, 700), new Size(880, 600) };
                    string[] themes = new string[] { "light", "dark" };

                    for (int t = 0; t < themes.Length; t++) {
                        form.ApplyThemeChoice(themes[t]);
                        for (int s = 0; s < sizes.Length; s++) {
                            form.ClientSize = sizes[s];
                            for (int page = 0; page < 6; page++) {
                                form.ShowFluentPage(page);
                                form.PerformLayout();
                                Application.DoEvents();
                                string label = string.Format("theme={0},size={1}x{2},page={3}", themes[t], sizes[s].Width, sizes[s].Height, page);
                                AssertNoClipping(form, label);
                            }
                        }
                    }

                    form.ClientSize = new Size(1040, 700);
                    form.ApplyThemeChoice("light");
                    CapturePage(form, 0, "local-providers.png");
                    CapturePage(form, 1, "local-chat.png");

                    form.ApplyThemeChoice("dark");
                    CapturePage(form, 0, "dark-providers.png");
                    CapturePage(form, 2, "dark-api.png");
                }

                Console.WriteLine("PASS: LocalUiChecks ({0} assertions)", _assertions);
                return 0;
            } catch (Exception ex) {
                Console.Error.WriteLine("FAIL: " + ex);
                return 1;
            } finally {
                Brand.FixtureDataDir = null;
                try { Directory.Delete(tempDir, true); } catch { }
            }
        }

        private static void Assert(bool cond, string message) {
            if (!cond) throw new InvalidOperationException("Assertion failed: " + message);
            _assertions++;
        }

        private static void AssertZeroExternalRuntimes() {
            AssemblyName[] refs = typeof(MainForm).Assembly.GetReferencedAssemblies();
            string[] forbidden = new string[] { "webview2", "node", "playwright", "patchright", "chromium" };
            for (int i = 0; i < refs.Length; i++) {
                string name = refs[i].Name.ToLowerInvariant();
                for (int j = 0; j < forbidden.Length; j++) {
                    Assert(!name.Contains(forbidden[j]), "Forbidden assembly reference: " + refs[i].Name);
                }
            }
            _assertions++;
        }

        private static void AssertControlIntegrity(MainForm form) {
            Control[] apiKey = form.Controls.Find("ApiKeyTextBox", true);
            Assert(apiKey.Length == 1, "ApiKeyTextBox missing");
            var tb = apiKey[0] as TextBox;
            Assert(tb != null && tb.UseSystemPasswordChar, "ApiKeyTextBox must mask key by default");

            Control[] providers = form.Controls.Find("ProvidersListView", true);
            Assert(providers.Length == 1, "ProvidersListView missing");
            var lv = providers[0] as ListView;
            Assert(lv != null && lv.Items.Count == 7, "Expected 7 providers in catalog");
            string firstStatus = lv.Items[0].SubItems[2].Text;
            Assert(firstStatus.Contains("генерация не проверена"), "Expected honest status distinction, got: " + firstStatus);
        }

        private static void AssertNoClipping(Form form, string label) {
            WalkBounds(form, form, label);
        }

        private static void WalkBounds(Control parent, Form root, string label) {
            var scrollParent = parent as ScrollableControl;
            bool allowVerticalScroll = scrollParent != null && scrollParent.AutoScroll;

            for (int i = 0; i < parent.Controls.Count; i++) {
                Control c = parent.Controls[i];
                if (!c.Visible) continue;
                if (c.Width <= 0 || c.Height <= 0) {
                    throw new InvalidOperationException(string.Format("[{0}] Control {1} ({2}) has empty size {3}x{4}", label, c.Name, c.GetType().Name, c.Width, c.Height));
                }
                if (c.Left < 0 || c.Top < 0) {
                    throw new InvalidOperationException(string.Format("[{0}] Control {1} has negative origin ({2},{3}) inside {4}", label, c.Name, c.Left, c.Top, parent.Name));
                }
                if (c.Right > parent.ClientSize.Width + 2) {
                    throw new InvalidOperationException(string.Format("[{0}] Control {1} ({2}) clipped horizontally: right={3} > parentWidth={4}", label, c.Name, c.Text, c.Right, parent.ClientSize.Width));
                }
                if (!allowVerticalScroll && c.Bottom > parent.ClientSize.Height + 2) {
                    throw new InvalidOperationException(string.Format("[{0}] Control {1} ({2}) clipped vertically: bottom={3} > parentHeight={4}", label, c.Name, c.Text, c.Bottom, parent.ClientSize.Height));
                }
                _assertions++;
                if (c.Controls.Count > 0) {
                    WalkBounds(c, root, label);
                }
            }
        }

        private static void CapturePage(MainForm form, int pageIndex, string fileName) {
            form.ShowFluentPage(pageIndex);
            form.PerformLayout();
            form.Refresh();
            Application.DoEvents();
            using (var bmp = new Bitmap(form.Width, form.Height)) {
                form.DrawToBitmap(bmp, new Rectangle(0, 0, form.Width, form.Height));
                bmp.Save(fileName, ImageFormat.Png);
            }
            Assert(File.Exists(fileName) && new FileInfo(fileName).Length > 1024, "Saved screenshot invalid: " + fileName);
        }
    }
}
