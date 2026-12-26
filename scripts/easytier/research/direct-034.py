"""Replay synthetic STUN observations and delayed UDP success in a temporary copy of LinkX 0.34.0."""
import hashlib
from pathlib import Path
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[3]
ARCHIVE = ROOT / "releases/linkx-v0.34.0/LinkX-EasyTier-source.tar.gz"
MANIFEST = ROOT / "docs/transport-0.34.0/SHA256SUMS.txt"
FIXTURE = r"""
#[cfg(test)]
mod linkx_tcp_samples {
    use super::*;

    fn classify(samples: &[(u8, u16)]) -> NatType {
        let local: SocketAddr = "192.0.2.20:34000".parse().unwrap();
        let answers = samples.iter().map(|&(server, port)| {
            let dest = SocketAddr::from(([198, 51, 100, server], 3478));
            BindRequestResponse {
                local_addr: local, stun_server_addr: dest, recv_from_addr: dest,
                mapped_socket_addr: Some(SocketAddr::from(([203, 0, 113, 20], port))),
                changed_socket_addr: None, change_ip: false, change_port: false,
                real_ip_changed: false, real_port_changed: false, latency_us: 100,
            }
        }).collect();
        StunNatTypeDetectResult::new(StunTransport::Tcp, local, answers).nat_type()
    }

    #[test]
    fn stable_endpoints_different_successful_subsets() {
        let a = (1, 41000);
        let b = (2, 41000);
        let c = (3, 41001);
        assert_eq!(classify(&[a, b]), NatType::FullCone);
        assert_eq!(classify(&[a, c]), NatType::Symmetric);
        assert_eq!(classify(&[a, b, c]), NatType::Symmetric);
        assert_eq!(classify(&[c, b, a]), NatType::Symmetric);
        assert_eq!(classify(&[b, a]), NatType::FullCone);
    }

    #[test]
    fn distinct_servers_and_port_preservation() {
        assert_eq!(classify(&[(1, 41000)]), NatType::Unknown);
        assert_eq!(classify(&[(1, 41000), (1, 41000)]), NatType::Unknown);
        assert_eq!(classify(&[(1, 34000), (2, 34000)]), NatType::NoPat);
        assert_eq!(classify(&[(1, 41000), (2, 41000), (3, 41000)]), NatType::FullCone);
    }
}
"""

def main():
    expected = next(line.split()[0] for line in MANIFEST.read_text().splitlines()
                    if line.split()[1] == ARCHIVE.name)
    if hashlib.sha256(ARCHIVE.read_bytes()).hexdigest() != expected:
        raise RuntimeError("Unexpected EasyTier archive")
    with tempfile.TemporaryDirectory(prefix="linkx-tcp-samples-") as scratch:
        with tarfile.open(ARCHIVE) as tar:
            tar.extractall(scratch, filter="data")
        native = Path(scratch) / "LinkX-EasyTier/native"
        client = native / "easytier-core/src/connectivity/stun/client.rs"
        with client.open("a") as out:
            out.write("\n" + FIXTURE)
        src = native / "easytier-core/src"
        tcp = src / "connectivity/hole_punch/tcp.rs"
        with tcp.open("a") as out:
            out.write("\n" + Path(__file__).with_name("tcp-034.rs").read_text())
        # Keep clocks aligned under Tokio's virtual time in the disposable test tree.
        task = src / "foundation/task.rs"
        task.write_text(task.read_text().replace("std::time::Instant", "tokio::time::Instant"))
        # The original UDP mock only allowed one bind.
        udp = native / "easytier-core/src/connectivity/hole_punch/udp/client.rs"
        text = udp.read_text()
        common = Path(__file__).with_name("startup.rs").read_text()
        common, marker, _ = common.partition("async fn linkx_timeline(")
        if not marker:
            raise RuntimeError("LinkX test fixture changed")
        common = common.replace("std::time::Instant", "tokio::time::Instant")
        common = common.replace("    nat: NatType,", "    nat: NatType,\n    change: bool,")
        common = common.replace("self.nat as i32", """(if self.change && self.start.elapsed().as_secs() < 19 {
                NatType::Unknown
            } else { self.nat }) as i32""")
        retry = Path(__file__).with_name("retry-034.rs").read_text()
        for old, new in [
            ("use quanta::Instant;", "use tokio::time::Instant;"),
            ("    struct MockSocket {", common + retry + "\n    struct MockSocket {"),
            ("    struct MockRuntime {", "    struct MockRuntime {\n        gate: Option<(Arc<ExternalTaskSignal>, u64)>,"),
            ("                drop_syn_packets: 0,", "                gate: None,\n                drop_syn_packets: 0,"),
            ("drop_syn_packets: AtomicUsize::new(self.drop_syn_packets),",
             """drop_syn_packets: AtomicUsize::new(if self.gate.as_ref().is_some_and(
                    |(signal, misses)| (signal.linkx_events()[24] >> 32) < *misses
                ) { usize::MAX } else { self.drop_syn_packets }),"""),
            ("assert_eq!(socket.local_addr()?.port(), 10000);",
             "if self.gate.is_none() { assert_eq!(socket.local_addr()?.port(), 10000); }"),
        ]:
            if text.count(old) != 1:
                raise RuntimeError("Unexpected mock layout: " + old)
            text = text.replace(old, new)
        udp.write_text(text)
        subprocess.run([
            "cargo", "test", "--locked", "--offline", "-j", "4",
            "-p", "easytier-core", "--lib", "--", "linkx_tcp_samples",
            "symmetric_tcp_nat_variants_are_ineligible_initiators",
            "sampled_servers_keep_first_two_and_at_most_one_extra",
            "connectivity::hole_punch::udp::task::",
            "linkx_tcp_timing", "linkx_retries", "--test-threads=1", "--nocapture",
        ], cwd=native, check=True)


if __name__ == "__main__":
    main()
