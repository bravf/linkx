"""Exercise the real scheduler and mocked I/O from a trusted LinkX source archive."""

import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path


def study(archive: Path) -> None:
    with tempfile.TemporaryDirectory(prefix="linkx-startup-") as scratch:
        with tarfile.open(archive) as src:
            src.extractall(scratch, filter="data")
        root = Path(scratch) / "LinkX-EasyTier/native"
        module = root / "easytier-core/src/connectivity/hole_punch/udp/client.rs"
        text = module.read_text()
        marker = "    struct MockSocket {"
        if text.count(marker) != 1:
            raise RuntimeError("Unexpected engine test module")
        fixture = Path(__file__).with_name("startup.rs").read_text()
        if "fn linkx_preflight_ms(" in text:
            # The extra fixture reserves one mock value for an RPC that never
            # completes. The actual socket handshake must still finish.
            hook = "self.easy_requests.lock().await.push(request);"
            if text.count(hook) != 1:
                raise RuntimeError("Unexpected signaling fixture")
            text = text.replace(hook, hook + """
            if self.next_port_index == u32::MAX {
                std::future::pending::<()>().await;
            }""")
            fixture += "\n" + Path(__file__).with_name("ready.rs").read_text()
        module.write_text(text.replace(marker, fixture + "\n" + marker))
        subprocess.run(
            [
                "cargo", "test", "--locked", "-j", "5", "-p", "easytier-core",
                "--lib", "--no-default-features", "--features",
                "ring-crypto,management,tcp-hole-punch,proxy-smoltcp-stack,aes-gcm",
                "linkx_startup_study", "--", "--nocapture",
            ],
            cwd=root,
            check=True,
        )


if __name__ == "__main__":
    study(Path(sys.argv[1]))
