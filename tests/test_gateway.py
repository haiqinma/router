"""Run Gateway lifecycle checks in an isolated local release directory."""
import json
import os
import shutil
import socket
import subprocess
import tempfile
import unittest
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


if __name__ == "__main__":
    unittest.main()
