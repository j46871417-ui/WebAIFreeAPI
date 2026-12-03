using System;
using System.Diagnostics;
using System.IO;
using System.Windows.Forms;

namespace WebAIFreeNative {

    internal static class Program {
        [STAThread]
        private static int Main(string[] args) {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);

            if (args != null && args.Length > 0 && args[0] == "--version") {
                Console.WriteLine(Brand.Name + " " + Brand.Version);
                return 0;
            }

            try {
                int rid = WindowsExecutionContext.IntegrityRid();
                string problem = WindowsExecutionContext.StartupProblem(rid);
                if (problem != null) {
                    MessageBox.Show(problem, Brand.Name, MessageBoxButtons.OK, MessageBoxIcon.Error);
                    return 5;
                }
            } catch { }

            string image = Path.GetFileNameWithoutExtension(typeof(Program).Assembly.Location);
            if (RecoveryTool.IsRecoveryCommand(image, args)) {
                bool uninstall = (args != null && args.Length > 0 && args[0] == "--uninstall") ||
                                 image.Equals("DagamiAIFreeUninstall", StringComparison.OrdinalIgnoreCase) ||
                                 image.Equals("WebAIFreeAPIUninstall", StringComparison.OrdinalIgnoreCase);
                RecoveryTool.RunForm(uninstall);
                return 0;
            }

            if (args != null && args.Length > 0 && args[0] == "--doctor") {
                string core = CoreBridge.LocateCoreExecutable();
                if (string.IsNullOrEmpty(core)) {
                    Console.Error.WriteLine("webaifree-core.exe not found");
                    return 1;
                }
                using (var p = Process.Start(new ProcessStartInfo(core, "--doctor") { UseShellExecute = false })) {
                    p.WaitForExit();
                    return p.ExitCode;
                }
            }

            bool preview = args != null && Array.IndexOf(args, "--preview") >= 0;
            bool startInTray = args != null && Array.IndexOf(args, "--autostart") >= 0;

            if (preview) {
                using (var form = new MainForm(null, false, true)) {
                    Application.Run(form);
                }
                return 0;
            }

            NativeLaunchBroker.Run(new NativeLaunchRequest { ShowWindow = !startInTray }, startInTray, false);
            return 0;
        }
    }
}
