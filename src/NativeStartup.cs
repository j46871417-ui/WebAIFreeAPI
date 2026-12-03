using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Text;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Xml;

namespace WebAIFreeNative {

    public static class WindowsExecutionContext {
        [DllImport("kernel32.dll")]
        private static extern IntPtr GetCurrentProcess();

        [DllImport("kernel32.dll")]
        private static extern bool CloseHandle(IntPtr handle);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern bool OpenProcessToken(IntPtr process, int access, out IntPtr token);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern bool GetTokenInformation(IntPtr token, int kind, IntPtr buffer, int length, out int needed);

        [DllImport("advapi32.dll")]
        private static extern IntPtr GetSidSubAuthorityCount(IntPtr sid);

        [DllImport("advapi32.dll")]
        private static extern IntPtr GetSidSubAuthority(IntPtr sid, int index);

        public static int IntegrityRid() {
            IntPtr token;
            if (!OpenProcessToken(GetCurrentProcess(), 8, out token)) {
                throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
            }
            try {
                int needed;
                GetTokenInformation(token, 25, IntPtr.Zero, 0, out needed);
                if (needed <= 0 || needed > 65536) throw new IOException("Invalid process integrity information.");
                IntPtr buffer = Marshal.AllocHGlobal(needed);
                try {
                    if (!GetTokenInformation(token, 25, buffer, needed, out needed)) {
                        throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
                    }
                    IntPtr sid = Marshal.ReadIntPtr(buffer);
                    int count = Marshal.ReadByte(GetSidSubAuthorityCount(sid));
                    if (count == 0) throw new IOException("Invalid process integrity SID.");
                    return Marshal.ReadInt32(GetSidSubAuthority(sid, count - 1));
                } finally {
                    Marshal.FreeHGlobal(buffer);
                }
            } finally {
                CloseHandle(token);
            }
        }

        public static string StartupProblem(int integrityRid) {
            if (integrityRid >= 8192) return null;
            return "Windows запустила эту копию Dagami AI Free с ограниченными правами (Low Integrity). Она не сможет сохранять настройки в LocalAppData или запускать браузер.\r\n\r\n" +
                   "Закройте эту копию, переместите папку с программой в обычную пользовательскую папку (например, LocalAppData) и запустите через Проводник.";
        }
    }

    public interface IStartupTaskStore {
        string Read(string name);
        void Write(string name, string xml, string userSid);
        void Delete(string name);
    }

    public sealed class WindowsStartupTaskStore : IStartupTaskStore {
        private string Call(string operation, string name, string xml, string sid) {
            var serializer = new JavaScriptSerializer { MaxJsonLength = 2097152 };
            string payload = Convert.ToBase64String(Encoding.UTF8.GetBytes(serializer.Serialize(new {
                Operation = operation,
                Name = name,
                Xml = xml,
                Sid = sid
            })));
            string script = @"
$ErrorActionPreference='Stop'
[Console]::OutputEncoding=New-Object Text.UTF8Encoding($false)
try {
 $p=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('PAYLOAD')) | ConvertFrom-Json
 $service=New-Object -ComObject Schedule.Service
 $service.Connect()
 $folder=$service.GetFolder('\')
 $xml=$null
 if($p.Operation -eq 'Read') {
  try { $task=$folder.GetTask([string]$p.Name); $xml=[string]$task.Xml }
  catch {
   $cause=$_.Exception
   while($cause.InnerException){$cause=$cause.InnerException}
   if(($cause.HResult -band 0xffff) -notin @(2,3)){throw}
  }
 } elseif($p.Operation -eq 'Write') {
  $null=$folder.RegisterTask([string]$p.Name,[string]$p.Xml,6,[string]$p.Sid,$null,3,$null)
 } elseif($p.Operation -eq 'Delete') {
  $folder.DeleteTask([string]$p.Name,0)
 } else { throw 'Invalid startup operation.' }
 [pscustomobject]@{Success=$true;Xml=$xml} | ConvertTo-Json -Compress -Depth 4
} catch {
 [pscustomobject]@{Success=$false;Message=$_.Exception.Message} | ConvertTo-Json -Compress
 exit 1
}
".Replace("PAYLOAD", payload);
            var start = new ProcessStartInfo(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), @"WindowsPowerShell\v1.0\powershell.exe"));
            start.Arguments = "-NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -EncodedCommand " + Convert.ToBase64String(Encoding.Unicode.GetBytes(script));
            start.UseShellExecute = false;
            start.CreateNoWindow = true;
            start.WindowStyle = ProcessWindowStyle.Hidden;
            start.RedirectStandardOutput = true;
            start.RedirectStandardError = true;
            start.StandardOutputEncoding = Encoding.UTF8;
            start.WorkingDirectory = Path.GetDirectoryName(start.FileName);
            using (var process = Process.Start(start)) {
                var output = Task.Factory.StartNew(() => process.StandardOutput.ReadToEnd());
                var errors = Task.Factory.StartNew(() => process.StandardError.ReadToEnd());
                if (!process.WaitForExit(20000)) {
                    process.Kill();
                    throw new IOException("Планировщик задач не ответил вовремя.");
                }
                Task.WaitAll(output, errors);
                if (string.IsNullOrWhiteSpace(output.Result)) {
                    throw new IOException("Планировщик завершился без отчёта. Код: " + process.ExitCode);
                }
                var result = serializer.Deserialize<Dictionary<string, object>>(output.Result);
                if (process.ExitCode != 0 || !Convert.ToBoolean(result["Success"])) {
                    throw new IOException("Ошибка планировщика: " + Convert.ToString(result["Message"]));
                }
                return result.ContainsKey("Xml") ? Convert.ToString(result["Xml"]) : null;
            }
        }

        public string Read(string name) {
            string xml = Call("Read", name, null, null);
            return string.IsNullOrEmpty(xml) ? null : xml;
        }

        public void Write(string name, string xml, string userSid) {
            Call("Write", name, xml, userSid);
        }

        public void Delete(string name) {
            Call("Delete", name, null, null);
        }
    }

    // Least-privilege per-user Task Scheduler autostart with XXE-disabled XML validation.
    public sealed class NativeStartup {
        private const string Namespace = "http://schemas.microsoft.com/windows/2004/02/mit/task";
        private const string Marker = "WebAIFreeAPI v2 user startup";
        private readonly IStartupTaskStore _store;
        private readonly string _sid;
        private readonly string _exe;

        public string TaskName {
            get { return "WebAIFreeAPI-Startup-" + _sid; }
        }

        public static NativeStartup Current {
            get { return new NativeStartup(new WindowsStartupTaskStore(), WindowsIdentity.GetCurrent().User.Value, typeof(NativeStartup).Assembly.Location); }
        }

        public NativeStartup(IStartupTaskStore tasks, string userSid, string executable) {
            _sid = new SecurityIdentifier(userSid).Value;
            _exe = Path.GetFullPath(executable);
            _store = tasks;
            if (!Path.GetExtension(_exe).Equals(".exe", StringComparison.OrdinalIgnoreCase)) {
                throw new ArgumentException("Для автозапуска требуется EXE программы.");
            }
        }

        private static XmlDocument Parse(string xml) {
            var doc = new XmlDocument { XmlResolver = null };
            var settings = new XmlReaderSettings {
                DtdProcessing = DtdProcessing.Prohibit,
                XmlResolver = null,
                MaxCharactersInDocument = 1048576
            };
            using (var reader = XmlReader.Create(new StringReader(xml), settings)) {
                doc.Load(reader);
            }
            return doc;
        }

        private static string Value(XmlDocument doc, XmlNamespaceManager ns, string path) {
            XmlNode node = doc.SelectSingleNode("/t:Task/" + path, ns);
            return node == null ? "" : node.InnerText;
        }

        private bool UserMatches(string value) {
            if (string.IsNullOrEmpty(value)) return false;
            if (string.Equals(value, _sid, StringComparison.OrdinalIgnoreCase)) return true;
            if (value.StartsWith("S-1-", StringComparison.OrdinalIgnoreCase)) return false;
            try {
                return string.Equals(new NTAccount(value).Translate(typeof(SecurityIdentifier)).Value, _sid, StringComparison.OrdinalIgnoreCase);
            } catch {
                return false;
            }
        }

        private bool Matches(string xml, bool currentPath, bool enabledOnly) {
            var doc = Parse(xml);
            var ns = new XmlNamespaceManager(doc.NameTable);
            ns.AddNamespace("t", Namespace);
            string runLevel = Value(doc, ns, "t:Principals/t:Principal/t:RunLevel");
            string logonType = Value(doc, ns, "t:Principals/t:Principal/t:LogonType");
            string triggerUser = Value(doc, ns, "t:Triggers/t:LogonTrigger/t:UserId");
            string command = Value(doc, ns, "t:Actions/t:Exec/t:Command").Trim().Trim('"');
            return Value(doc, ns, "t:RegistrationInfo/t:Description") == Marker &&
                   UserMatches(Value(doc, ns, "t:Principals/t:Principal/t:UserId")) &&
                   (string.IsNullOrEmpty(logonType) || logonType == "InteractiveToken") &&
                   (string.IsNullOrEmpty(runLevel) || runLevel == "LeastPrivilege") &&
                   (string.IsNullOrEmpty(triggerUser) || UserMatches(triggerUser)) &&
                   Value(doc, ns, "t:Actions/t:Exec/t:Arguments") == "--autostart" &&
                   doc.SelectNodes("/t:Task/t:Actions/*", ns).Count == 1 &&
                   doc.SelectNodes("/t:Task/t:Triggers/*", ns).Count == 1 &&
                   (!currentPath || string.Equals(command, _exe, StringComparison.OrdinalIgnoreCase)) &&
                   (!enabledOnly || Value(doc, ns, "t:Settings/t:Enabled") != "false");
        }

        public bool IsEnabled() {
            string xml = _store.Read(TaskName);
            return xml != null && Matches(xml, true, true);
        }

        public string TaskXml() {
            var doc = new XmlDocument();
            XmlElement task = doc.CreateElement("Task", Namespace);
            task.SetAttribute("version", "1.2");
            doc.AppendChild(task);

            Action<XmlElement, string, string> addText = delegate(XmlElement parent, string name, string value) {
                XmlElement el = doc.CreateElement(name, Namespace);
                el.InnerText = value;
                parent.AppendChild(el);
            };
            Func<XmlElement, string, XmlElement> addNode = delegate(XmlElement parent, string name) {
                XmlElement el = doc.CreateElement(name, Namespace);
                parent.AppendChild(el);
                return el;
            };

            XmlElement info = addNode(task, "RegistrationInfo");
            addText(info, "Description", Marker);
            XmlElement trigger = addNode(addNode(task, "Triggers"), "LogonTrigger");
            addText(trigger, "Enabled", "true");
            addText(trigger, "UserId", _sid);
            addText(trigger, "Delay", "PT10S");
            XmlElement principal = addNode(addNode(task, "Principals"), "Principal");
            principal.SetAttribute("id", "User");
            addText(principal, "UserId", _sid);
            addText(principal, "LogonType", "InteractiveToken");
            addText(principal, "RunLevel", "LeastPrivilege");
            XmlElement settings = addNode(task, "Settings");
            addText(settings, "MultipleInstancesPolicy", "IgnoreNew");
            addText(settings, "DisallowStartIfOnBatteries", "false");
            addText(settings, "StopIfGoingOnBatteries", "false");
            addText(settings, "StartWhenAvailable", "true");
            addText(settings, "AllowStartOnDemand", "true");
            addText(settings, "Enabled", "true");
            addText(settings, "ExecutionTimeLimit", "PT0S");
            XmlElement actions = addNode(task, "Actions");
            actions.SetAttribute("Context", "User");
            XmlElement exec = addNode(actions, "Exec");
            addText(exec, "Command", _exe);
            addText(exec, "Arguments", "--autostart");
            addText(exec, "WorkingDirectory", Path.GetDirectoryName(_exe));
            return doc.OuterXml;
        }

        public void SetEnabled(bool enabled) {
            string old = _store.Read(TaskName);
            if (old != null && !Matches(old, false, false)) {
                throw new InvalidOperationException("Задача автозапуска изменена вне WebAIFreeAPI и не была перезаписана.");
            }
            if (enabled) {
                if (!File.Exists(_exe)) throw new FileNotFoundException("EXE для автозапуска не найден.", _exe);
                _store.Write(TaskName, TaskXml(), _sid);
                if (!IsEnabled()) throw new IOException("Проверка автозапуска после записи не прошла.");
            } else if (old != null) {
                _store.Delete(TaskName);
                if (_store.Read(TaskName) != null) throw new IOException("Удаление задачи автозапуска не подтверждено.");
            }
        }
    }
}
