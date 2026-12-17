"""Run Gateway lifecycle checks in an isolated local release directory."""
import json
import os
import shutil
import socket
import subprocess
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]


def local_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class GatewayLifecycle(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="router-gateway-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root / "scripts").mkdir()
        for name in ("starter.sh", "health-check.sh", "upgrade.sh", "run-with-env.sh"):
            shutil.copy2(ROOT / "scripts" / name, self.root / "scripts")
        subprocess.run(
            ["go", "build", "-o", str(self.root / "build/router"), "./cmd/router"],
            cwd=ROOT, check=True,
        )
        self.env = {k: v for k, v in os.environ.items()
                    if not k.startswith(("ROUTER_", "HEALTH_"))}
        self.env.update(
            ROUTER_MODE="gateway", HEALTH_LOG_DIR=str(self.root / "logs"),
            ROUTER_GATEWAY_SHARED_TOKEN="test-router-shared-token-1234567890",
            ROUTER_GATEWAY_UPSTREAM_API_KEY="test-local-upstream",
            ROUTER_GATEWAY_OPENAI_API_KEY="test-openai-upstream",
            ROUTER_GATEWAY_GEMINI_API_KEY="test-gemini-upstream",
        )
        self.pid = self.root / "run/router-gateway.pid"
        self.config = self.root / "config.gateway.yaml"
        self.addCleanup(self.stop_gateway)

    def script(self, name, *args, success=True):
        result = subprocess.run(
            ["bash", f"scripts/{name}.sh", *args], env=self.env, cwd=self.root,
            timeout=45, capture_output=True, text=True,
        )
        self.assertEqual(result.returncode == 0, success, result.stdout + result.stderr)
        return result.stdout

    def stop_gateway(self):
        if self.pid.exists():
            self.script("starter", "stop")

    def check_ready(self):
        report = json.loads(self.script("health-check", "--level", "all", "--format", "json"))
        self.assertEqual(report["status"], "pass", report)
        self.assertEqual(report["summary"]["passed"], 4, report)

    def test_gateway_start_restart_and_upgrade(self):
        port = local_port()
        self.config.write_text(
            f"gateway:\n  port: {port}\n  upstream_base_url: http://127.0.0.1:1\n"
        )
        self.script("starter", "start")
        self.check_ready()
        self.script("starter", "restart")
        self.check_ready()
        self.stop_gateway()

        target = self.root / "new"
        target.mkdir()
        self.script("upgrade", "copy-config", self.root, target)
        self.script("upgrade", "post-copy", self.root, target)
        copied = target / self.config.name
        self.assertEqual(copied.read_bytes(), self.config.read_bytes())
        self.assertFalse((target / "config.yaml").exists())

        # The existing listener can also answer /readyz. The second startup
        # must still report its own bind failure and clean up its PID file.
        first = subprocess.Popen(
            ["./build/router", "--mode", "gateway"], env=self.env, cwd=self.root,
            stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT,
        )
        try:
            self.script("health-check", "--level", "readiness", "--wait", "4")
            self.script("starter", "start", success=False)
            self.assertFalse(self.pid.exists())
            self.assertIsNone(first.poll())
            self.env.update(ROUTER_CONFIG=str(copied), ROUTER_PORT=str(local_port()))
            self.script("starter", "start")
            self.check_ready()
        finally:
            first.terminate()
            first.wait(timeout=10)

        # Installing a service with a partial file must fail even when the
        # launching shell already has both settings.
        partial = self.root / "incomplete.env"
        partial.write_text("ROUTER_GATEWAY_SHARED_TOKEN=test-router-shared-token-1234567890\n")
        self.script("run-with-env", "--validate", partial, success=False)
        openai_only = self.root / "openai-only.env"
        openai_only.write_text(
            "ROUTER_GATEWAY_SHARED_TOKEN=test-router-shared-token-1234567890\n"
            "ROUTER_GATEWAY_OPENAI_API_KEY=test-openai-upstream\n"
        )
        self.script("run-with-env", "--validate", openai_only)

    def test_gateway_routes_provider_requests_and_replaces_credentials(self):
        received = {"anthropic": [], "openai": [], "gemini": []}
        credentials = {
            "anthropic": ("X-Api-Key", "test-local-upstream"),
            "openai": ("Authorization", "Bearer test-openai-upstream"),
            "gemini": ("X-Goog-Api-Key", "test-gemini-upstream"),
        }
        servers = {}
        def make_handler(provider_name):
            provider_received = received[provider_name]
            provider_header, _expected_key = credentials[provider_name]

            class Handler(BaseHTTPRequestHandler):
                def do_GET(self):
                    self.respond()

                def do_POST(self):
                    self.respond()

                def respond(self):
                    provider_received.append((self.command, self.path, self.headers.get(provider_header)))
                    self.send_response(200)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", "11")
                    self.end_headers()
                    self.wfile.write(b'{"ok":true}')

                def log_message(self, _format, *_args):
                    pass

            return Handler

        for provider in received:
            server = ThreadingHTTPServer(("127.0.0.1", 0), make_handler(provider))
            threading.Thread(target=server.serve_forever, daemon=True).start()
            servers[provider] = server
            self.addCleanup(server.shutdown)
            self.addCleanup(server.server_close)

        port = local_port()
        self.config.write_text(
            "gateway:\n"
            f"  port: {port}\n"
            f"  upstream_base_url: http://127.0.0.1:{servers['anthropic'].server_port}\n"
            f"  openai_base_url: http://127.0.0.1:{servers['openai'].server_port}\n"
            f"  gemini_base_url: http://127.0.0.1:{servers['gemini'].server_port}\n"
        )
        self.env["ROUTER_PORT"] = str(port)
        self.script("starter", "start")
        self.addCleanup(self.stop_gateway)

        requests = (
            ("anthropic", "POST", "/v1/messages", {"X-Api-Key": self.env["ROUTER_GATEWAY_SHARED_TOKEN"], "Anthropic-Version": "2023-06-01"}),
            ("openai", "POST", "/v1/responses", {"Authorization": "Bearer " + self.env["ROUTER_GATEWAY_SHARED_TOKEN"]}),
            ("gemini", "POST", "/v1beta/models/gemini-test:generateContent", {"X-Goog-Api-Key": self.env["ROUTER_GATEWAY_SHARED_TOKEN"]}),
            ("gemini", "POST", "/v1beta/openai/chat/completions", {"Authorization": "Bearer " + self.env["ROUTER_GATEWAY_SHARED_TOKEN"]}),
        )
        import urllib.request

        for provider, method, path, headers in requests:
            request = urllib.request.Request(
                f"http://127.0.0.1:{port}{path}", data=b"{}", headers=headers, method=method,
            )
            with urllib.request.urlopen(request, timeout=5) as response:
                self.assertEqual(response.status, 200)
                self.assertEqual(response.read(), b'{"ok":true}')
        self.assertEqual(received["anthropic"], [("POST", "/v1/messages", credentials["anthropic"][1])])
        self.assertEqual(received["openai"], [("POST", "/v1/responses", credentials["openai"][1])])
        self.assertEqual(received["gemini"], [
            ("POST", "/v1beta/models/gemini-test:generateContent", credentials["gemini"][1]),
            ("POST", "/v1beta/openai/chat/completions", credentials["gemini"][1]),
        ])


if __name__ == "__main__":
    unittest.main()
