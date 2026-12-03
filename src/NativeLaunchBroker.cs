using System;
using System.Diagnostics;
using System.IO;
using System.IO.Pipes;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

namespace WebAIFreeNative {

    public sealed class NativeLaunchRequest {
        public string TargetPage { get; set; }
        public bool Recovery { get; set; }
        public bool ShowWindow { get; set; }
    }

    // Per-user single-instance Mutex + NamedPipe IPC locked down to current user SID.
    public sealed class NativeLaunchBroker : IDisposable {
        public static string UserName {
            get { return "WebAIFreeAPI.Launch.v2." + WindowsIdentity.GetCurrent().User.Value; }
        }

        private readonly string _name;
        private readonly Func<NativeLaunchRequest, string> _launch;
        private volatile bool _running;
        private NamedPipeServerStream _server;
        private Thread _thread;

        public NativeLaunchBroker(string name, Func<NativeLaunchRequest, string> launch) {
            _name = name;
            _launch = launch;
        }

        public void Start() {
            _running = true;
            _thread = new Thread(Serve);
            _thread.IsBackground = true;
            _thread.Start();
        }

        private static byte[] ReadExact(Stream stream, int length) {
            var buffer = new byte[length];
            int offset = 0;
            while (offset < length) {
                var ar = stream.BeginRead(buffer, offset, length - offset, null, null);
                using (ar.AsyncWaitHandle) {
                    if (!ar.AsyncWaitHandle.WaitOne(15000)) throw new TimeoutException("Launch IPC timeout.");
                    int n = stream.EndRead(ar);
                    if (n == 0) throw new EndOfStreamException();
                    offset += n;
                }
            }
            return buffer;
        }

        private static void WriteMessage(Stream stream, string message) {
            byte[] bytes = Encoding.UTF8.GetBytes(message ?? "");
            if (bytes.Length > 4096) throw new InvalidDataException("Launch message too large.");
            byte[] size = BitConverter.GetBytes(bytes.Length);
            stream.Write(size, 0, size.Length);
            stream.Write(bytes, 0, bytes.Length);
            stream.Flush();
        }

        private static string ReadMessage(Stream stream) {
            int length = BitConverter.ToInt32(ReadExact(stream, 4), 0);
            if (length < 0 || length > 4096) throw new InvalidDataException("Invalid launch message length.");
            return Encoding.UTF8.GetString(ReadExact(stream, length));
        }

        private void Serve() {
            while (_running) {
                try {
                    var security = new PipeSecurity();
                    security.SetAccessRuleProtection(true, false);
                    security.AddAccessRule(new PipeAccessRule(new SecurityIdentifier(WellKnownSidType.NetworkSid, null), PipeAccessRights.FullControl, AccessControlType.Deny));
                    security.AddAccessRule(new PipeAccessRule(WindowsIdentity.GetCurrent().User, PipeAccessRights.FullControl, AccessControlType.Allow));
                    using (var server = new NamedPipeServerStream(_name, PipeDirection.InOut, 1, PipeTransmissionMode.Byte, PipeOptions.Asynchronous, 4096, 4096, security)) {
                        _server = server;
                        if (!_running) return;
                        server.WaitForConnection();
                        var request = new JavaScriptSerializer { MaxJsonLength = 4096 }.Deserialize<NativeLaunchRequest>(ReadMessage(server));
                        if (request == null) throw new InvalidDataException("Empty launch request.");
                        string error = _launch(request);
                        WriteMessage(server, error ?? "");
                    }
                } catch (Exception ex) {
                    if (_running) Logger.Log("[Launch IPC] " + ex.GetType().Name);
                } finally {
                    _server = null;
                }
            }
        }

        public static string Send(string name, NativeLaunchRequest request, int deadlineMs) {
            var clock = Stopwatch.StartNew();
            while (clock.ElapsedMilliseconds < deadlineMs) {
                bool sent = false;
                try {
                    using (var client = new NamedPipeClientStream(".", name, PipeDirection.InOut, PipeOptions.Asynchronous, TokenImpersonationLevel.Identification)) {
                        client.Connect(Math.Min(500, Math.Max(1, deadlineMs - (int)clock.ElapsedMilliseconds)));
                        sent = true;
                        WriteMessage(client, new JavaScriptSerializer().Serialize(request ?? new NativeLaunchRequest()));
                        return ReadMessage(client);
                    }
                } catch (TimeoutException) {
                    if (sent) return "WebAIFreeAPI уже обрабатывает запрос. Проверьте окно или значок в трее.";
                } catch (IOException) {
                    if (sent) return "Канал активации закрылся после отправки запроса.";
                }
                Thread.Sleep(100);
            }
            return "Не удалось связаться с запущенным окном WebAIFreeAPI.";
        }

        public void Dispose() {
            _running = false;
            try {
                if (_server != null) _server.Dispose();
            } catch { }
        }

        public static void Run(NativeLaunchRequest initial, bool startInTray, bool preview) {
            bool owner = false;
            using (var mutex = new Mutex(false, @"Local\" + UserName)) {
                try {
                    owner = mutex.WaitOne(0);
                } catch (AbandonedMutexException) {
                    owner = true;
                }
                if (!owner) {
                    if (startInTray) return;
                    var req = initial ?? new NativeLaunchRequest { ShowWindow = true };
                    req.ShowWindow = true;
                    string err = Send(UserName, req, 10000);
                    if (!string.IsNullOrEmpty(err)) {
                        MessageBox.Show(err, Brand.Name, MessageBoxButtons.OK, MessageBoxIcon.Warning);
                    }
                    return;
                }
                try {
                    using (var form = new MainForm(null, startInTray, preview)) {
                        IntPtr handle = form.Handle;
                        using (var broker = new NativeLaunchBroker(UserName, delegate(NativeLaunchRequest req) {
                            try {
                                return (string)form.Invoke(new Func<string>(delegate() {
                                    return form.HandleRemoteActivation(req);
                                }));
                            } catch (Exception ex) {
                                return ex.Message;
                            }
                        })) {
                            broker.Start();
                            Application.Run(form);
                        }
                    }
                } finally {
                    mutex.ReleaseMutex();
                }
            }
        }
    }
}
