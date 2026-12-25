"""Exercise LinkX's collector with mock STUN sockets in a disposable source copy."""
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile

def replace(text, old, new):
    if text.count(old) != 1:
        raise RuntimeError('Unexpected fixture layout: ' + old)
    return text.replace(old, new)

with tempfile.TemporaryDirectory(prefix="linkx-observation-") as temp:
    with tarfile.open(sys.argv[1]) as src:
        src.extractall(temp, filter="data")
    root = Path(temp) / "LinkX-EasyTier/native"
    stun = root / "easytier-core/src/connectivity/stun"
    client = stun / "client.rs"
    client.write_text(replace(client.read_text(), "        let mut tids = Vec::new();", """
        if change_ip || change_port {
            tokio::time::sleep(Duration::from_secs(3)).await;
            anyhow::bail!("mock filtering check timed out");
        }
        let mut tids = Vec::new();"""))
    file = stun / "collector.rs"
    s = replace(file.read_text(), 'local_addr: "0.0.0.0:40000".parse().unwrap(),',
        'local_addr: SocketAddr::from(([0,0,0,0],40000+self.udp_binds.lock().unwrap().len() as u16)),')
    s = replace(s, "                self.mapped_addr,", """
                SocketAddr::new(self.mapped_addr.ip(), match self.local_addr.port() {
                    40001 if addr.port() == 3479 => 41300,
                    40001 => 41000,
                    40002 => 41600,
                    40003 if addr.port() == 3479 => 42001,
                    40003 => 42000,
                    40004 => 42002,
                    _ => panic!("unexpected extra observation"),
                }),""")
    test = """
    #[tokio::test]
    async fn linkx_recheck_with_fresh_sockets() {
        let runtime = Arc::new(MockRuntime::default());
        let collector = StunInfoCollector::new(
            runtime.clone(), Arc::new(MockDns), SocketContext::default(),
            vec!["192.0.2.1:3478".into(), "192.0.2.2:3479".into()],
            vec![], vec![],
        );
        collector.get_stun_info();
        tokio::time::sleep(Duration::from_millis(1400)).await;
        assert_eq!(collector.get_stun_info().udp_nat_type, NatType::SymmetricEasyInc as i32);
        tokio::time::sleep(Duration::from_millis(2000)).await;
        assert_eq!(collector.get_stun_info().udp_nat_type, NatType::SymmetricEasyInc as i32);
        assert_eq!(runtime.udp_binds.lock().unwrap().len(),4);
    }
"""
    file.write_text(s.rstrip()[:-1] + test + "}\n")
    subprocess.run(["cargo","test","--locked","-j","5","-p","easytier-core","--lib",
        "--no-default-features","--features","ring-crypto,management,tcp-hole-punch,proxy-smoltcp-stack,aes-gcm",
        "linkx_recheck_with_fresh_sockets","--","--nocapture"], cwd=root,check=True)
