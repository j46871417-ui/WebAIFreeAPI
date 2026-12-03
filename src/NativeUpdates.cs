using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;
using System.Text.RegularExpressions;
using System.Web.Script.Serialization;

namespace WebAIFreeNative {

    public sealed class UpdateAsset {
        public string Name { get; set; }
        public string Url { get; set; }
        public string Sha256 { get; set; }
        public long Size { get; set; }
    }

    public sealed class UpdateRelease {
        public string Tag { get; set; }
        public string PageUrl { get; set; }
        public bool Prerelease { get; set; }
        public UpdateAsset Archive { get; set; }
    }

    public static class NativeUpdates {
        public const long MaxBinaryBytes = 128 * 1024 * 1024;
        private static readonly byte[] Entropy = Encoding.UTF8.GetBytes("WebAIFreeAPI.Updates.v2");

        public static bool IsElevated() {
            using (var id = WindowsIdentity.GetCurrent()) {
                var principal = new WindowsPrincipal(id);
                return principal.IsInRole(WindowsBuiltInRole.Administrator);
            }
        }

        public static bool AllowedReleaseUri(Uri uri) {
            if (uri == null || !uri.IsAbsoluteUri) return false;
            if (!string.Equals(uri.Scheme, "https", StringComparison.OrdinalIgnoreCase)) return false;
            if (uri.Port != 443) return false;
            if (!string.IsNullOrEmpty(uri.UserInfo)) return false;
            string host = uri.Host.ToLowerInvariant();
            return host == "api.github.com" ||
                   host == "github.com" ||
                   host == "release-assets.githubusercontent.com" ||
                   host == "objects.githubusercontent.com";
        }

        public static string Sha256Hex(byte[] data) {
            using (var sha = SHA256.Create()) {
                return BitConverter.ToString(sha.ComputeHash(data)).Replace("-", "").ToLowerInvariant();
            }
        }

        public static string FileSha256Hex(string path) {
            using (var fs = File.OpenRead(path))
            using (var sha = SHA256.Create()) {
                return BitConverter.ToString(sha.ComputeHash(fs)).Replace("-", "").ToLowerInvariant();
            }
        }

        public static void VerifyFileSha256(string path, string expectedSha256) {
            if (string.IsNullOrEmpty(expectedSha256) || !Regex.IsMatch(expectedSha256, @"\A[0-9a-fA-F]{64}\z")) {
                throw new InvalidDataException("Отсутствует или некорректен ожидаемый SHA-256 хеш обновления.");
            }
            string actual = FileSha256Hex(path);
            if (!string.Equals(actual, expectedSha256, StringComparison.OrdinalIgnoreCase)) {
                throw new InvalidDataException(string.Format("Не совпал SHA-256 файла обновления: ожидался {0}, получен {1}.", expectedSha256, actual));
            }
        }

        public static void AtomicWriteBytes(string path, byte[] data) {
            Directory.CreateDirectory(Path.GetDirectoryName(path));
            string tmp = path + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                File.WriteAllBytes(tmp, data);
                if (File.Exists(path)) {
                    File.Replace(tmp, path, null);
                } else {
                    File.Move(tmp, path);
                }
            } finally {
                if (File.Exists(tmp)) File.Delete(tmp);
            }
        }

        public static void SaveProtected<T>(string path, T value) {
            byte[] plain = Encoding.UTF8.GetBytes(new JavaScriptSerializer().Serialize(value));
            AtomicWriteBytes(path, ProtectedData.Protect(plain, Entropy, DataProtectionScope.CurrentUser));
        }

        public static T ReadProtected<T>(string path) {
            byte[] plain = ProtectedData.Unprotect(File.ReadAllBytes(path), Entropy, DataProtectionScope.CurrentUser);
            return new JavaScriptSerializer().Deserialize<T>(Encoding.UTF8.GetString(plain));
        }

        public static UpdateRelease CheckLatest(bool includePrereleases) {
            ServicePointManager.SecurityProtocol |= SecurityProtocolType.Tls12;
            string apiUrl = "https://api.github.com/repos/" + Brand.Repository + "/releases?per_page=20";
            byte[] jsonBytes = FetchAllowedHttps(new Uri(apiUrl), 4 * 1024 * 1024);
            string json = Encoding.UTF8.GetString(jsonBytes);
            var serializer = new JavaScriptSerializer { MaxJsonLength = 4 * 1024 * 1024 };
            var entries = serializer.DeserializeObject(json) as object[];
            if (entries == null) throw new InvalidDataException("GitHub вернул некорректный список релизов.");

            for (int i = 0; i < entries.Length; i++) {
                var r = entries[i] as Dictionary<string, object>;
                if (r == null) continue;
                if (r.ContainsKey("draft") && Convert.ToBoolean(r["draft"])) continue;
                bool pre = r.ContainsKey("prerelease") && Convert.ToBoolean(r["prerelease"]);
                if (!includePrereleases && pre) continue;

                string tag = Convert.ToString(r["tag_name"]);
                string pageUrl = Convert.ToString(r["html_url"]);
                Uri pageUri;
                if (!Uri.TryCreate(pageUrl, UriKind.Absolute, out pageUri) || !AllowedReleaseUri(pageUri)) continue;

                var assets = r.ContainsKey("assets") ? r["assets"] as object[] : null;
                if (assets == null) continue;
                for (int j = 0; j < assets.Length; j++) {
                    var a = assets[j] as Dictionary<string, object>;
                    if (a == null) continue;
                    string name = Convert.ToString(a["name"]);
                    if (!name.EndsWith("-windows.zip", StringComparison.OrdinalIgnoreCase)) continue;
                    string url = Convert.ToString(a["browser_download_url"]);
                    Uri assetUri;
                    if (!Uri.TryCreate(url, UriKind.Absolute, out assetUri) || !AllowedReleaseUri(assetUri)) continue;
                    string digest = a.ContainsKey("digest") ? Convert.ToString(a["digest"]) : "";
                    string sha = digest.StartsWith("sha256:", StringComparison.Ordinal) ? digest.Substring(7) : "";
                    if (!Regex.IsMatch(sha, @"\A[0-9a-fA-F]{64}\z")) continue;
                    long size = Convert.ToInt64(a["size"]);
                    if (size <= 0 || size > MaxBinaryBytes) continue;

                    return new UpdateRelease {
                        Tag = tag,
                        PageUrl = pageUrl,
                        Prerelease = pre,
                        Archive = new UpdateAsset {
                            Name = name,
                            Url = url,
                            Sha256 = sha.ToLowerInvariant(),
                            Size = size
                        }
                    };
                }
            }
            return null;
        }

        private static byte[] FetchAllowedHttps(Uri initial, long maxBytes) {
            Uri uri = initial;
            for (int hop = 0; hop < 6; hop++) {
                if (!AllowedReleaseUri(uri)) {
                    throw new InvalidDataException("Запрещённый адрес обновления: " + uri);
                }
                var req = (HttpWebRequest)WebRequest.Create(uri);
                req.Method = "GET";
                req.AllowAutoRedirect = false;
                req.Timeout = 15000;
                req.ReadWriteTimeout = 20000;
                req.UserAgent = Brand.Name + "/" + Brand.Version;
                req.Accept = "application/vnd.github+json";
                using (var resp = (HttpWebResponse)req.GetResponse()) {
                    int code = (int)resp.StatusCode;
                    if (code >= 300 && code < 400) {
                        string loc = resp.Headers["Location"];
                        if (string.IsNullOrEmpty(loc)) throw new InvalidDataException("Пустое перенаправление обновления.");
                        uri = new Uri(uri, loc);
                        continue;
                    }
                    if (resp.ContentLength > maxBytes) throw new InvalidDataException("Размер обновления превышает лимит.");
                    using (var ms = new MemoryStream())
                    using (var input = resp.GetResponseStream()) {
                        var buf = new byte[65536];
                        int n;
                        while ((n = input.Read(buf, 0, buf.Length)) > 0) {
                            if (ms.Length + n > maxBytes) throw new InvalidDataException("Превышен размер обновления.");
                            ms.Write(buf, 0, n);
                        }
                        return ms.ToArray();
                    }
                }
            }
            throw new InvalidDataException("Слишком много перенаправлений при проверке обновлений.");
        }
    }
}
