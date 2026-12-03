using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;

namespace WebAIFreeNative {

    public sealed class CoreBridge : IDisposable {
        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern IntPtr CreateJobObjectW(IntPtr lpJobAttributes, string lpName);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool SetInformationJobObject(IntPtr hJob, int infoClass, IntPtr lpJobObjectInfo, uint cbJobObjectInfoLength);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool AssignProcessToJobObject(IntPtr hJob, IntPtr hProcess);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool CloseHandle(IntPtr hObject);

        [StructLayout(LayoutKind.Sequential)]
        private struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
            public long PerProcessUserTimeLimit;
            public long PerJobUserTimeLimit;
            public uint LimitFlags;
            public UIntPtr MinimumWorkingSetSize;
            public UIntPtr MaximumWorkingSetSize;
            public uint ActiveProcessLimit;
            public UIntPtr Affinity;
            public uint PriorityClass;
            public uint SchedulingClass;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct IO_COUNTERS {
            public ulong ReadOperationCount;
            public ulong WriteOperationCount;
            public ulong OtherOperationCount;
            public ulong ReadTransferCount;
            public ulong WriteTransferCount;
            public ulong OtherTransferCount;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
            public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
            public IO_COUNTERS IoInfo;
            public UIntPtr ProcessMemoryLimit;
            public UIntPtr JobMemoryLimit;
            public UIntPtr PeakProcessMemoryUsed;
            public UIntPtr PeakJobMemoryUsed;
        }

        private const int JobObjectExtendedLimitInformationClass = 9;
        private const uint JobObjectLimitBreakawayOk = 0x00000800;
        private const uint JobObjectLimitKillOnJobClose = 0x00002000;

        private readonly object _chatLock = new object();
        private HttpWebRequest _activeChatReq;
        private Process _process;
        private IntPtr _jobHandle;
        private bool _disposed;

        public string ControlUrl { get; private set; }
        public string ControlToken { get; private set; }
        public string ApiUrl { get; private set; }
        public int CorePid { get; private set; }

        public bool IsRunning {
            get { return _process != null && !_process.HasExited && !string.IsNullOrEmpty(ControlUrl); }
        }

        public static string LocateCoreExecutable() {
            string baseDir = AppDomain.CurrentDomain.BaseDirectory;
            string[] candidates = new string[] {
                Path.Combine(baseDir, "webaifree-core.exe"),
                Path.Combine(baseDir, "..", "webaifree-core.exe"),
                Path.Combine(baseDir, "dist-portable", "v2", "webaifree-core.exe")
            };
            for (int i = 0; i < candidates.Length; i++) {
                string full = Path.GetFullPath(candidates[i]);
                if (File.Exists(full)) return full;
            }
            return null;
        }

        private static string GenerateControlToken() {
            var bytes = new byte[32];
            using (var rng = new RNGCryptoServiceProvider()) {
                rng.GetBytes(bytes);
            }
            var sb = new StringBuilder(64);
            for (int i = 0; i < bytes.Length; i++) {
                sb.Append(bytes[i].ToString("x2"));
            }
            return sb.ToString();
        }

        public void Start(string stateDir) {
            if (IsRunning) return;

            string coreExe = LocateCoreExecutable();
            if (string.IsNullOrEmpty(coreExe)) {
                throw new FileNotFoundException("Не найден webaifree-core.exe рядом с DagamiAIFree.exe.");
            }
            if (string.IsNullOrEmpty(stateDir)) {
                stateDir = Brand.DataDir;
            }
            Directory.CreateDirectory(stateDir);

            ControlToken = GenerateControlToken();
            _jobHandle = CreateKillOnCloseJob();

            var psi = new ProcessStartInfo();
            psi.FileName = coreExe;
            psi.Arguments = string.Format("--serve --control-stdin --state-dir \"{0}\"", stateDir.Replace("\"", ""));
            psi.WorkingDirectory = Path.GetDirectoryName(coreExe);
            psi.UseShellExecute = false;
            psi.CreateNoWindow = true;
            psi.WindowStyle = ProcessWindowStyle.Hidden;
            psi.RedirectStandardInput = true;
            psi.RedirectStandardOutput = true;
            psi.RedirectStandardError = true;
            psi.StandardOutputEncoding = Encoding.UTF8;
            psi.StandardErrorEncoding = Encoding.UTF8;

            _process = Process.Start(psi);
            if (_process == null) {
                throw new IOException("Не удалось запустить процесс webaifree-core.exe.");
            }
            CorePid = _process.Id;
            if (_jobHandle != IntPtr.Zero) {
                try { AssignProcessToJobObject(_jobHandle, _process.Handle); } catch { }
            }

            _process.ErrorDataReceived += delegate(object s, DataReceivedEventArgs e) {
                if (!string.IsNullOrEmpty(e.Data)) Logger.Log("[core] " + e.Data);
            };
            _process.BeginErrorReadLine();

            // Write control token via stdin pipe (never in CLI argv or environment).
            _process.StandardInput.WriteLine(ControlToken);
            _process.StandardInput.Flush();

            string handshakeLine = ReadHandshakeLine(_process, 15000);
            if (string.IsNullOrEmpty(handshakeLine)) {
                StopProcessNow();
                throw new IOException("webaifree-core.exe завершился без handshake Control API.");
            }

            var serializer = new JavaScriptSerializer();
            var info = serializer.DeserializeObject(handshakeLine) as Dictionary<string, object>;
            if (info == null || !info.ContainsKey("control_url")) {
                StopProcessNow();
                throw new IOException("Некорректный handshake от webaifree-core.exe.");
            }
            ControlUrl = Convert.ToString(info["control_url"]);
            ApiUrl = info.ContainsKey("api_url") ? Convert.ToString(info["api_url"]) : "";
            Logger.Log("CoreBridge connected: " + ControlUrl);
        }

        private static IntPtr CreateKillOnCloseJob() {
            IntPtr job = CreateJobObjectW(IntPtr.Zero, null);
            if (job == IntPtr.Zero) return IntPtr.Zero;
            try {
                var info = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
                info.BasicLimitInformation.LimitFlags = JobObjectLimitKillOnJobClose | JobObjectLimitBreakawayOk;
                int size = Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
                IntPtr ptr = Marshal.AllocHGlobal(size);
                try {
                    Marshal.StructureToPtr(info, ptr, false);
                    if (!SetInformationJobObject(job, JobObjectExtendedLimitInformationClass, ptr, (uint)size)) {
                        CloseHandle(job);
                        return IntPtr.Zero;
                    }
                    return job;
                } finally {
                    Marshal.FreeHGlobal(ptr);
                }
            } catch {
                CloseHandle(job);
                return IntPtr.Zero;
            }
        }

        private static string ReadHandshakeLine(Process proc, int timeoutMs) {
            string line = null;
            Exception readErr = null;
            var done = new ManualResetEventSlim(false);
            var t = new Thread(delegate() {
                try { line = proc.StandardOutput.ReadLine(); }
                catch (Exception ex) { readErr = ex; }
                finally { done.Set(); }
            });
            t.IsBackground = true;
            t.Start();
            if (!done.Wait(timeoutMs)) return null;
            if (readErr != null) return null;
            return line;
        }

        public string RequestRaw(string method, string path, string jsonBody, int timeoutMs) {
            if (string.IsNullOrEmpty(ControlUrl)) throw new InvalidOperationException("CoreBridge is not started.");
            var req = (HttpWebRequest)WebRequest.Create(ControlUrl + path);
            req.Method = method;
            req.Timeout = timeoutMs;
            req.ReadWriteTimeout = timeoutMs;
            req.Headers["Authorization"] = "Bearer " + ControlToken;
            if (method == "POST" || method == "PUT") {
                byte[] bytes = Encoding.UTF8.GetBytes(string.IsNullOrEmpty(jsonBody) ? "{}" : jsonBody);
                req.ContentType = "application/json; charset=utf-8";
                req.ContentLength = bytes.Length;
                using (Stream s = req.GetRequestStream()) {
                    s.Write(bytes, 0, bytes.Length);
                }
            }
            try {
                using (var resp = (HttpWebResponse)req.GetResponse())
                using (var reader = new StreamReader(resp.GetResponseStream(), Encoding.UTF8)) {
                    return reader.ReadToEnd();
                }
            } catch (WebException wex) {
                if (wex.Response != null) {
                    using (var errResp = (HttpWebResponse)wex.Response)
                    using (var reader = new StreamReader(errResp.GetResponseStream(), Encoding.UTF8)) {
                        string body = reader.ReadToEnd();
                        string detail = body;
                        try {
                            var parsed = new JavaScriptSerializer().DeserializeObject(body) as Dictionary<string, object>;
                            if (parsed != null && parsed.ContainsKey("error")) {
                                string errMsg = Convert.ToString(parsed["error"]);
                                if (!string.IsNullOrEmpty(errMsg)) detail = errMsg;
                            }
                        } catch { }
                        throw new IOException(string.Format("HTTP {0}: {1}", (int)errResp.StatusCode, detail));
                    }
                }
                throw;
            }
        }

        public Dictionary<string, object> RequestJson(string method, string path, object bodyObj, int timeoutMs) {
            var serializer = new JavaScriptSerializer { MaxJsonLength = 8 * 1024 * 1024 };
            string jsonBody = bodyObj == null ? "{}" : serializer.Serialize(bodyObj);
            string raw = RequestRaw(method, path, jsonBody, timeoutMs);
            return serializer.DeserializeObject(raw) as Dictionary<string, object>;
        }

        public Dictionary<string, object> GetHealth() {
            return RequestJson("GET", "/control/health", null, 5000);
        }

        public Dictionary<string, object> GetSnapshot() {
            return RequestJson("GET", "/control/snapshot", null, 10000);
        }

        public string GetDoctorJson() {
            return RequestRaw("GET", "/control/doctor", null, 10000);
        }

        public Dictionary<string, object> LoginProvider(string providerId) {
            return RequestJson("POST", "/control/providers/" + Uri.EscapeDataString(providerId) + "/login", new { }, 300000);
        }

        public Dictionary<string, object> VerifyProvider(string providerId) {
            return RequestJson("POST", "/control/providers/" + Uri.EscapeDataString(providerId) + "/verify", new { }, 120000);
        }

        public Dictionary<string, object> LogoutProvider(string providerId) {
            return RequestJson("POST", "/control/providers/" + Uri.EscapeDataString(providerId) + "/logout", new { }, 15000);
        }

        public Dictionary<string, object> StartApi() {
            return RequestJson("POST", "/control/api/start", new { }, 10000);
        }

        public Dictionary<string, object> StopApi() {
            return RequestJson("POST", "/control/api/stop", new { }, 10000);
        }

        public Dictionary<string, object> SaveSettings(Dictionary<string, object> settings) {
            return RequestJson("PUT", "/control/settings", settings, 10000);
        }

        public Dictionary<string, object> RegenerateKey() {
            return RequestJson("POST", "/control/keys/regenerate", new { }, 10000);
        }

        public Dictionary<string, object> RunRecovery(bool resetSettings, bool cleanLocks, bool clearProfiles) {
            return RequestJson("POST", "/control/recovery", new {
                ResetSettings = resetSettings,
                CleanLocks = cleanLocks,
                ClearProfiles = clearProfiles
            }, 30000);
        }

        public void CancelActiveChat() {
            lock (_chatLock) {
                if (_activeChatReq != null) {
                    try { _activeChatReq.Abort(); } catch { }
                }
            }
        }

        public string StreamChat(string provider, string model, string prompt, bool thinking, bool search, Action<string> onDelta) {
            if (string.IsNullOrEmpty(ControlUrl)) throw new InvalidOperationException("CoreBridge is not started.");
            var serializer = new JavaScriptSerializer { MaxJsonLength = 4 * 1024 * 1024 };
            string payload = serializer.Serialize(new {
                provider = provider,
                model = model,
                prompt = prompt,
                thinking = thinking,
                search = search
            });
            byte[] bytes = Encoding.UTF8.GetBytes(payload);

            var req = (HttpWebRequest)WebRequest.Create(ControlUrl + "/control/chat");
            req.Method = "POST";
            req.Timeout = 200000;
            req.ReadWriteTimeout = 200000;
            req.ContentType = "application/json; charset=utf-8";
            req.Headers["Authorization"] = "Bearer " + ControlToken;
            req.ContentLength = bytes.Length;

            lock (_chatLock) {
                _activeChatReq = req;
            }
            try {
                using (Stream s = req.GetRequestStream()) {
                    s.Write(bytes, 0, bytes.Length);
                }
                string finalText = "";
                using (var resp = (HttpWebResponse)req.GetResponse())
                using (var reader = new StreamReader(resp.GetResponseStream(), Encoding.UTF8)) {
                    string line;
                    while ((line = reader.ReadLine()) != null) {
                        if (string.IsNullOrWhiteSpace(line)) continue;
                        var evt = serializer.DeserializeObject(line) as Dictionary<string, object>;
                        if (evt == null || !evt.ContainsKey("type")) continue;
                        string typ = Convert.ToString(evt["type"]);
                        if (typ == "delta") {
                            string delta = evt.ContainsKey("text") ? Convert.ToString(evt["text"]) : "";
                            if (!string.IsNullOrEmpty(delta) && onDelta != null) onDelta(delta);
                        } else if (typ == "done") {
                            finalText = evt.ContainsKey("text") ? Convert.ToString(evt["text"]) : "";
                        } else if (typ == "error") {
                            string msg = evt.ContainsKey("message") ? Convert.ToString(evt["message"]) : "Provider error";
                            throw new IOException(msg);
                        }
                    }
                }
                return finalText;
            } finally {
                lock (_chatLock) {
                    if (_activeChatReq == req) _activeChatReq = null;
                }
            }
        }

        public void Shutdown() {
            if (_disposed) return;
            try {
                if (!string.IsNullOrEmpty(ControlUrl)) {
                    RequestRaw("POST", "/control/shutdown", "{}", 2000);
                }
            } catch { }
            StopProcessNow();
        }

        private void StopProcessNow() {
            try {
                if (_process != null) {
                    try { _process.StandardInput.Close(); } catch { }
                    if (!_process.HasExited) {
                        if (!_process.WaitForExit(3000)) {
                            _process.Kill();
                            _process.WaitForExit(2000);
                        }
                    }
                    _process.Dispose();
                    _process = null;
                }
            } catch { }
            if (_jobHandle != IntPtr.Zero) {
                try { CloseHandle(_jobHandle); } catch { }
                _jobHandle = IntPtr.Zero;
            }
        }

        public void Dispose() {
            if (_disposed) return;
            Shutdown();
            _disposed = true;
        }
    }
}
