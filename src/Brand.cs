using System;
using System.Drawing;
using System.IO;
using System.Reflection;
using System.Text;
using System.Text.RegularExpressions;

namespace WebAIFreeNative {

    public static class Brand {
        public const string Name = "Dagami AI Free";
        public const string Subtitle = "v2.0.0 Alpha";
        public const string Version = "2.0.0-alpha.1";
        public const string ReleaseTag = "v2.0.0-alpha.1";
        public const string Repository = "j46871417-ui/WebAIFreeAPI";
        public const string RepoUrl = "https://github.com/j46871417-ui/WebAIFreeAPI";

        // Test isolation override (never mutates user LocalAppData during fixtures).
        public static string FixtureDataDir { get; set; }

        public static string DataDir {
            get {
                if (!string.IsNullOrEmpty(FixtureDataDir)) return FixtureDataDir;
                string env = Environment.GetEnvironmentVariable("WEBAIFREE_STATE_DIR");
                if (!string.IsNullOrEmpty(env)) return Path.GetFullPath(env.Trim());
                return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "WebAIFreeAPI");
            }
        }

        public static string LogsDir {
            get { return Path.Combine(DataDir, "logs"); }
        }

        public static Icon LoadIcon() {
            try {
                using (Stream s = Assembly.GetExecutingAssembly().GetManifestResourceStream("WebAIFreeAPI.ico")) {
                    if (s != null) return new Icon(s);
                }
            } catch { }
            try {
                return Icon.ExtractAssociatedIcon(typeof(Brand).Assembly.Location);
            } catch { }
            return SystemIcons.Application;
        }

        public static Image LoadImage() {
            try {
                using (Stream s = Assembly.GetExecutingAssembly().GetManifestResourceStream("WebAIFreeAPI.png")) {
                    if (s != null) {
                        using (var img = Image.FromStream(s)) {
                            return new Bitmap(img);
                        }
                    }
                }
            } catch { }
            var bmp = new Bitmap(64, 64);
            using (var g = Graphics.FromImage(bmp)) {
                g.Clear(Color.FromArgb(30, 107, 235));
            }
            return bmp;
        }
    }

    public static class Logger {
        private static readonly object LogLock = new object();
        private const long MaxLogBytes = 2 * 1024 * 1024;
        private static readonly Regex ReBearer = new Regex(@"(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}", RegexOptions.Compiled);
        private static readonly Regex ReToken = new Regex(@"\b(?:wafa_[a-fA-F0-9]{16,}|sk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,})\b", RegexOptions.Compiled);
        private static readonly Regex ReUserHome = new Regex(@"(?i)([A-Z]:\\Users\\)([^\\/\r\n""']+)", RegexOptions.Compiled);

        public static string Redact(string text) {
            if (string.IsNullOrEmpty(text)) return "";
            string s = ReBearer.Replace(text, "$1 [REDACTED]");
            s = ReToken.Replace(s, "[REDACTED_TOKEN]");
            s = ReUserHome.Replace(s, "${1}[user]");
            return s;
        }

        public static string LogFilePath {
            get { return Path.Combine(Brand.LogsDir, "gui.log"); }
        }

        public static void Log(string message) {
            if (string.IsNullOrEmpty(message)) return;
            string line = string.Format("{0:yyyy-MM-dd HH:mm:ss}  {1}", DateTime.Now, Redact(message));
            lock (LogLock) {
                try {
                    Directory.CreateDirectory(Brand.LogsDir);
                    string path = LogFilePath;
                    if (File.Exists(path) && new FileInfo(path).Length > MaxLogBytes) {
                        string old = path + ".old";
                        if (File.Exists(old)) File.Delete(old);
                        File.Move(path, old);
                    }
                    File.AppendAllText(path, line + Environment.NewLine, new UTF8Encoding(false));
                } catch { }
            }
        }

        public static void SaveToFile(string path, string content) {
            File.WriteAllText(path, Redact(content ?? ""), new UTF8Encoding(false));
        }
    }
}
