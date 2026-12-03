using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Net.Sockets;
using System.Threading;
using WebAIFreeNative;

namespace WebAIFreeNativeChecks {

    internal static class SecurityReviewChecks {
        private static int _assertions;

        private static int Main() {
            string tempDir = Path.Combine(Path.GetTempPath(), "wafa-sec-check-" + Guid.NewGuid().ToString("N"));
            Directory.CreateDirectory(tempDir);
            Brand.FixtureDataDir = tempDir;

            try {
                CheckLoopbackPeer();
                CheckLaunchBrokerIpc();
                CheckCoreBridgeControlPlane(tempDir);
                CheckUpdatesAllowlistAndDigest(tempDir);

                Console.WriteLine("PASS: SecurityReviewChecks ({0} assertions)", _assertions);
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

        private static void CheckLoopbackPeer() {
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();
            try {
                int port = ((IPEndPoint)listener.LocalEndpoint).Port;
                TcpClient client = null;
                Exception clientErr = null;
                var done = new ManualResetEventSlim(false);
                var t = new Thread(delegate() {
                    try {
                        client = new TcpClient();
                        client.Connect(IPAddress.Loopback, port);
                    } catch (Exception ex) {
                        clientErr = ex;
                    } finally {
                        done.Set();
                    }
                });
                t.IsBackground = true;
                t.Start();

                using (TcpClient serverClient = listener.AcceptTcpClient()) {
                    Assert(done.Wait(5000) && clientErr == null, "Loopback TcpClient connect failed");
                    Assert(LoopbackPeer.IsCurrentUser(serverClient), "LoopbackPeer.IsCurrentUser should accept current-user loopback connection");
                    if (client != null) client.Close();
                }
            } finally {
                listener.Stop();
            }
        }

        private static void CheckLaunchBrokerIpc() {
            string pipeName = "WebAIFreeAPI.TestPipe." + Guid.NewGuid().ToString("N");
            NativeLaunchRequest received = null;
            using (var broker = new NativeLaunchBroker(pipeName, delegate(NativeLaunchRequest req) {
                received = req;
                return "";
            })) {
                broker.Start();
                string err = NativeLaunchBroker.Send(pipeName, new NativeLaunchRequest {
                    TargetPage = "diagnostics",
                    ShowWindow = true
                }, 5000);
                Assert(err == "", "NativeLaunchBroker.Send returned error: " + err);
                Assert(received != null && received.TargetPage == "diagnostics" && received.ShowWindow, "Broker callback did not receive expected request");
            }
        }

        private static void CheckCoreBridgeControlPlane(string tempDir) {
            using (var bridge = new CoreBridge()) {
                bridge.Start(tempDir);
                Assert(bridge.IsRunning, "CoreBridge should be running after Start");
                Assert(bridge.ControlUrl.StartsWith("http://127.0.0.1:", StringComparison.Ordinal), "ControlUrl must bind strictly to 127.0.0.1: " + bridge.ControlUrl);
                Assert(bridge.ControlToken != null && bridge.ControlToken.Length == 64, "ControlToken must be 64 hex chars");

                Dictionary<string, object> health = bridge.GetHealth();
                Assert(health != null && health.ContainsKey("ok") && Convert.ToBoolean(health["ok"]), "GetHealth ok must be true");

                Dictionary<string, object> snap = bridge.GetSnapshot();
                Assert(snap != null && snap.ContainsKey("providers"), "GetSnapshot missing providers");
                var providers = snap["providers"] as object[];
                Assert(providers != null && providers.Length == 7, "Expected 7 providers in Control snapshot");

                // Unauthenticated request to Control endpoint MUST return HTTP 401.
                var req = (HttpWebRequest)WebRequest.Create(bridge.ControlUrl + "/control/health");
                req.Method = "GET";
                req.Timeout = 5000;
                bool unauthorized = false;
                try {
                    using (req.GetResponse()) { }
                } catch (WebException wex) {
                    var resp = wex.Response as HttpWebResponse;
                    if (resp != null && resp.StatusCode == HttpStatusCode.Unauthorized) {
                        unauthorized = true;
                    }
                }
                Assert(unauthorized, "Unauthenticated /control/health request must return 401 Unauthorized");

                bridge.Dispose();
                Assert(!bridge.IsRunning, "CoreBridge must stop cleanly after Dispose");
            }
        }

        private static void CheckUpdatesAllowlistAndDigest(string tempDir) {
            Assert(NativeUpdates.AllowedReleaseUri(new Uri("https://api.github.com/repos/j46871417-ui/WebAIFreeAPI/releases")), "Should allow GitHub API HTTPS URI");
            Assert(NativeUpdates.AllowedReleaseUri(new Uri("https://objects.githubusercontent.com/file.zip")), "Should allow GitHub release CDN");
            Assert(!NativeUpdates.AllowedReleaseUri(new Uri("http://api.github.com/repos/j46871417-ui/WebAIFreeAPI/releases")), "Must reject plain HTTP");
            Assert(!NativeUpdates.AllowedReleaseUri(new Uri("https://evil.example.com/release.zip")), "Must reject non-GitHub host");
            Assert(!NativeUpdates.AllowedReleaseUri(new Uri("https://user@github.com/file.zip")), "Must reject URI userinfo");

            string samplePath = Path.Combine(tempDir, "sample-update.bin");
            byte[] payload = new byte[] { 1, 2, 3, 4, 5, 6, 7, 8 };
            File.WriteAllBytes(samplePath, payload);
            string goodHash = NativeUpdates.Sha256Hex(payload);

            NativeUpdates.VerifyFileSha256(samplePath, goodHash);
            _assertions++;

            bool rejectedBad = false;
            try {
                NativeUpdates.VerifyFileSha256(samplePath, new string('0', 64));
            } catch (InvalidDataException) {
                rejectedBad = true;
            }
            Assert(rejectedBad, "VerifyFileSha256 must reject mismatched digest");

            bool rejectedEmpty = false;
            try {
                NativeUpdates.VerifyFileSha256(samplePath, "");
            } catch (InvalidDataException) {
                rejectedEmpty = true;
            }
            Assert(rejectedEmpty, "VerifyFileSha256 must reject empty digest");
        }
    }
}
