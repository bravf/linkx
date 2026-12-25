// Finite, in-process lab. No production configuration, host routes or external discovery.
use easytier::{
    common::config::{ConfigLoader, TomlConfigLoader},
    instance::factory::{NativeCoreInstance, native_instance_manager_with_runtime},
};
use easytier_core::{
    gateway::{DataPlaneTcpListener, DataPlaneTcpStream},
    peers::credential_manager::{
        CredentialCreateOptions, CredentialUpsertOptions, GeneratedCredential,
    },
};
use std::{net::SocketAddr, sync::Arc, time::Duration};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    time::{Instant, sleep, timeout},
};
use uuid::Uuid;

type Node = Arc<NativeCoreInstance>;
const WAIT: Duration = Duration::from_secs(5);
const PROBE: Duration = Duration::from_millis(900);
const ENTRY: u16 = 19431;
const OTHER: u16 = 19432;
const ACL: &str = r#"
[[acl.acl_v1.chains]]
name="deny-forward"
chain_type=3
enabled=true
default_action=2
[[acl.acl_v1.chains]]
name="entry-only"
chain_type=1
enabled=true
default_action=2
[[acl.acl_v1.chains.rules]]
name="service"
enabled=true
priority=100
protocol=5
ports=["19431"]
action=1
"#;
fn addr(i: u8, port: u16) -> SocketAddr {
    ([10, 144, 0, i], port).into()
}
fn nonce() -> String {
    Uuid::new_v4().simple().to_string()
}
struct Endpoint {
    node: Node,
    key: [u8; 32],
    alias: String,
}
impl Endpoint {
    async fn start(
        i: u8,
        network: &str,
        credential: Option<&GeneratedCredential>,
        peers: &[u16],
        direct: bool,
    ) -> Self {
        let seed = i >= 4;
        let host = i == 1;
        let alias = format!("n-{}", &nonce()[..12]);
        let listener = if seed || host {
            r#""tcp://127.0.0.1:0""#
        } else {
            ""
        };
        let name = if seed { nonce() } else { network.to_string() };
        let secret = if credential.is_none() {
            format!("network_secret=\"{}\"", nonce())
        } else {
            String::new()
        };
        let private = credential
            .map(|c| format!("local_private_key=\"{}\"", c.secret))
            .unwrap_or_default();
        let connectors = peers
            .iter()
            .map(|port| format!("[[peer]]\nuri=\"tcp://127.0.0.1:{port}\"\n"))
            .collect::<String>();
        let acl = if host || seed { ACL } else { "" };
        let config = format!(
            r#"
instance_name="{alias}"
hostname="{alias}"
ipv4="10.144.0.{i}/24"
listeners=[{listener}]
stun_servers=[]
stun_servers_v6=[]
tcp_stun_servers=[]
[network_identity]
network_name="{name}"
{secret}
[secure_mode]
enabled=true
{private}
{connectors}
[flags]
no_tun=true
bind_device=false
private_mode={restricted}
relay_all_peer_rpc=false
relay_network_whitelist="{whitelist}"
disable_relay_data={restricted}
disable_p2p={disable}
need_p2p={need}
disable_tcp_hole_punching=true
disable_udp_hole_punching=true
disable_upnp=true
enable_ipv6=false
enable_exit_node=false
accept_dns=false
use_smoltcp=true
enable_encryption=true
disable_kcp_input=true
disable_quic_input=true
multi_thread=false
{acl}
"#,
            restricted = !seed,
            whitelist = if seed { network } else { "" },
            disable = !(direct && host),
            need = direct && host
        );
        let cfg = TomlConfigLoader::new_from_str(&config)
            .unwrap_or_else(|_| panic!("invalid lab configuration"));
        assert_eq!(
            cfg.get_network_identity().network_secret.is_none(),
            credential.is_some()
        );
        if host || seed {
            let chains = cfg.get_acl().unwrap().acl_v1.unwrap().chains;
            assert_eq!(chains.len(), 2);
            assert!(chains.iter().all(|c| c.enabled && c.default_action == 2));
            assert!(chains.iter().any(|c| c.chain_type == 3));
        }
        let key = cfg
            .get_secure_mode()
            .unwrap()
            .public_key()
            .unwrap()
            .to_bytes();
        let manager = native_instance_manager_with_runtime(tokio::runtime::Handle::current());
        let node = manager
            .create(cfg, ())
            .unwrap_or_else(|_| panic!("creating node {i}"));
        node.start()
            .await
            .unwrap_or_else(|_| panic!("starting node {i}"));
        assert!(
            node.running_listeners()
                .iter()
                .all(|u| u.scheme() == "ring" || u.host_str() == Some("127.0.0.1"))
        );
        Self { node, key, alias }
    }
    fn port(&self) -> u16 {
        self.node
            .running_listeners()
            .iter()
            .find(|x| x.scheme() == "tcp")
            .unwrap()
            .port()
            .unwrap()
    }
    fn issue(&self) -> GeneratedCredential {
        self.node
            .generate_credential(CredentialCreateOptions {
                groups: vec![],
                allow_relay: false,
                allowed_proxy_cidrs: vec![],
                ttl: Duration::from_secs(600),
                credential_id: None,
                reusable: false,
            })
            .expect("issue")
    }
    async fn sees(&self, other: &Self) -> bool {
        self.node
            .route_snapshots()
            .await
            .iter()
            .any(|r| r.peer_id == other.node.peer_id() && r.ipv4_addr.is_some())
    }
    async fn bound(&self, other: &Self) -> bool {
        self.node.peer_snapshots().await.iter().any(|p| {
            p.peer_id == other.node.peer_id()
                && p.conns
                    .iter()
                    .any(|c| !c.is_closed && c.noise_remote_static_pubkey.as_slice() == other.key)
        })
    }
    async fn inspect(&self, other: &Self, label: &str) {
        let routes = self.node.route_snapshots().await;
        let events = self.node.management_events();
        let event_alias = events.iter().any(|s| s.contains(&other.alias));
        let event_id = events
            .iter()
            .any(|s| s.contains(&other.node.peer_id().to_string()));
        if let Some(r) = routes.iter().find(|r| r.peer_id == other.node.peer_id()) {
            println!(
                "{label} route=true ip={} alias={} uuid={} version={} flags={} stun={} public6={} proxy_count={} event_alias={event_alias} event_peer={event_id} direct_key={}",
                r.ipv4_addr.is_some(),
                r.hostname == other.alias,
                !r.inst_id.is_empty(),
                !r.version.is_empty(),
                r.feature_flag.is_some(),
                r.stun_info.is_some(),
                r.public_ipv6_addr.is_some() || r.ipv6_public_addr_prefix.is_some(),
                r.proxy_cidrs.len(),
                self.bound(other).await
            );
        } else {
            println!("{label} route=false event_alias={event_alias} event_peer={event_id}");
        }
    }
}
async fn ready(h: &Endpoint, x: &Endpoint) {
    timeout(Duration::from_secs(16), async {
        while !h.sees(x).await || !x.sees(h).await {
            sleep(Duration::from_millis(60)).await;
        }
    })
    .await
    .expect("no reciprocal route");
}
// No guest-side ACL here. The host/seed must enforce the policy independently.
async fn probe(
    src: &Endpoint,
    i: u8,
    dst: &Endpoint,
    j: u8,
    port: u16,
    label: &str,
) -> (bool, bool) {
    let mut listener = dst.node.data_plane_tcp_bind(port, WAIT).await.unwrap();
    let tx = src.node.data_plane_udp_bind(0, WAIT).await.unwrap();
    let rx = dst.node.data_plane_udp_bind(port, WAIT).await.unwrap();
    let target = addr(j, port);
    let tcp = async {
        let (dial, accept) = tokio::join!(
            src.node.data_plane_tcp_connect(target, PROBE),
            timeout(PROBE, listener.accept())
        );
        let Ok(accepted) = accept else {
            assert!(dial.is_err(), "dial without accept");
            return false;
        };
        let (mut server, from) = accepted.unwrap();
        assert_eq!(from.ip(), addr(i, 0).ip());
        let mut client = dial.unwrap();
        client.write_u32(101).await.unwrap();
        assert_eq!(server.read_u32().await.unwrap(), 101);
        true
    };
    let udp = async {
        let mut buf = [0; 16];
        let marker = *Uuid::new_v4().as_bytes();
        assert_eq!(tx.send_to(&marker, target).await.unwrap(), 16);
        let Ok(recv) = timeout(PROBE, rx.recv_from(&mut buf)).await else {
            return false;
        };
        let (n, from) = recv.unwrap();
        assert_eq!(n, 16);
        assert_eq!(buf, marker);
        assert_eq!(from, tx.local_addr());
        assert_eq!(from.ip(), addr(i, 0).ip());
        true
    };
    let (t, u) = tokio::join!(tcp, udp);
    println!("{label} tcp={t} udp={u}");
    (t, u)
}

// Test-only service table. A temporary per-member token models an authenticated
// session reference. It is not the production TLS handshake or proof of identity.
type Flow = (DataPlaneTcpStream, DataPlaneTcpStream);
struct Grants {
    tokens: [[u8; 16]; 2],
    rules: [[bool; 2]; 2],
}
impl Grants {
    async fn open(
        &self,
        src: &Endpoint,
        i: u8,
        service: u8,
        l: &mut DataPlaneTcpListener,
    ) -> Option<Flow> {
        let (dial, accept) = tokio::join!(
            src.node.data_plane_tcp_connect(addr(1, ENTRY), WAIT),
            timeout(WAIT, l.accept())
        );
        let mut client = dial.unwrap();
        let (mut server, from) = accept.unwrap().unwrap();
        assert_eq!(from, client.local_addr());
        client
            .write_all(&self.tokens[(i - 2) as usize])
            .await
            .unwrap();
        client.write_u8(service).await.unwrap();
        let mut token = [0; 16];
        server.read_exact(&mut token).await.unwrap();
        let svc = server.read_u8().await.unwrap();
        let member = self.tokens.iter().position(|t| *t == token)?;
        if addr(member as u8 + 2, 0).ip() != from.ip() || !*self.rules[member].get(svc as usize)? {
            return None;
        }
        Some((client, server))
    }
}
async fn exchange((c, s): &mut Flow, n: u64) {
    c.write_u64(n).await.unwrap();
    let r = s.read_u64().await.unwrap();
    assert_eq!(r, n);
    s.write_u64(r).await.unwrap();
    assert_eq!(c.read_u64().await.unwrap(), n);
}
async fn close((mut c, mut s): Flow) {
    s.shutdown().await.unwrap();
    assert_eq!(timeout(WAIT, c.read(&mut [0])).await.unwrap().unwrap(), 0);
}
// Control: a single native bootstrap instance for two independent networks.
// Even the virtual destination and service port are identical in the two rooms.
async fn rooms(order: &str) -> bool {
    let na = nonce();
    let nb = nonce();
    let seed = Endpoint::start(4, &format!("{na} {nb}"), None, &[], false).await;
    let uplink = [seed.port()];
    let ha = Endpoint::start(1, &na, None, &uplink, false).await;
    let hb = Endpoint::start(1, &nb, None, &uplink, false).await;
    let ca = ha.issue();
    let cb = hb.issue();
    let fa = Endpoint::start(2, &na, Some(&ca), &uplink, false);
    let fb = Endpoint::start(3, &nb, Some(&cb), &uplink, false);
    let (a, b) = match order {
        "ab" => {
            let a = fa.await;
            ready(&ha, &a).await;
            (a, fb.await)
        }
        "ba" => {
            let b = fb.await;
            ready(&hb, &b).await;
            (fa.await, b)
        }
        "both" => tokio::join!(fa, fb),
        _ => panic!("unknown order"),
    };
    tokio::join!(ready(&ha, &a), ready(&hb, &b));
    sleep(Duration::from_secs(1)).await;
    let networks = seed.node.foreign_network_snapshots(false).await;
    assert_eq!(networks.len(), 2);
    for (name, h, x) in [(&na, &ha, &a), (&nb, &hb, &b)] {
        let peers = &networks.get(name).expect("missing network").peers;
        assert_eq!(peers.len(), 2);
        for node in [h, x] {
            assert!(
                peers
                    .iter()
                    .any(|p| p.peer_id == node.node.peer_id() && !p.conns.is_empty())
            );
        }
        assert!(!x.bound(h).await && !h.bound(x).await);
    }
    let isolated = |from: &Endpoint, other: &Endpoint, other_host: &Endpoint| {
        let node = from.node.clone();
        let ids = [other.node.peer_id(), other_host.node.peer_id()];
        let aliases = [other.alias.clone(), other_host.alias.clone()];
        async move {
            node.route_snapshots()
                .await
                .iter()
                .all(|r| !ids.contains(&r.peer_id) && !aliases.contains(&r.hostname))
        }
    };
    a.inspect(&b, "AB").await;
    b.inspect(&a, "BA").await;
    let private = isolated(&a, &b, &hb).await && isolated(&b, &a, &ha).await;
    let (first, second) = tokio::join!(
        probe(&a, 2, &ha, 1, ENTRY, "A-HA allowed"),
        probe(&b, 3, &hb, 1, ENTRY, "B-HB allowed")
    );
    assert_eq!((first, second), ((true, true), (true, true)));
    let ab = probe(&a, 2, &b, 3, ENTRY, "A-B").await;
    let ba = probe(&b, 3, &a, 2, ENTRY, "B-A").await;
    let mut la = ha.node.data_plane_tcp_bind(ENTRY, WAIT).await.unwrap();
    let mut lb = hb.node.data_plane_tcp_bind(ENTRY, WAIT).await.unwrap();
    let grants = Grants {
        tokens: [*Uuid::new_v4().as_bytes(), *Uuid::new_v4().as_bytes()],
        rules: [[true, true], [false, true]],
    };
    let (ax, by) = tokio::join!(
        grants.open(&a, 2, 0, &mut la),
        grants.open(&b, 3, 1, &mut lb)
    );
    let mut ax = ax.unwrap();
    let mut by = by.unwrap();
    for n in 1..=32 {
        tokio::join!(exchange(&mut ax, 1000 + n), exchange(&mut by, 2000 + n));
    }
    let private = private && isolated(&a, &b, &hb).await && isolated(&b, &a, &ha).await;
    close(ax).await;
    drop(la);
    let retire = async {
        assert!(ha.node.revoke_credential(&ca.credential_id).unwrap());
        timeout(WAIT, async {
            while ha.sees(&a).await {
                sleep(Duration::from_millis(50)).await;
            }
        })
        .await
        .expect("A still attached");
        a.node.stop().await;
        ha.node.stop().await;
    };
    let keep = async {
        for n in 33..=96 {
            exchange(&mut by, 2000 + n).await;
            sleep(Duration::from_millis(20)).await;
        }
    };
    tokio::join!(retire, keep);
    exchange(&mut by, 2097).await;
    assert!(seed.node.is_ready() && hb.node.is_ready() && hb.sees(&b).await);
    println!(
        "two_rooms=true routes_private={private} same_address=true B_ordered_echoes=97 B_reconnects=0"
    );
    drop((by, lb));
    b.node.stop().await;
    hb.node.stop().await;
    seed.node.stop().await;
    private && ab == (false, false) && ba == (false, false)
}

async fn scenario(mode: &str, order: &str) -> bool {
    if mode == "rooms" {
        return rooms(order).await;
    }
    let network = nonce();
    let seed = if mode == "direct" {
        None
    } else {
        Some(Endpoint::start(4, &network, None, &[], false).await)
    };
    // Control: two independent foreign-network relays, reachable only via
    // the allocated connector in this lab. No production admission is implied.
    let second = if mode == "split" {
        Some(Endpoint::start(5, &network, None, &[], false).await)
    } else {
        None
    };
    let uplink: Vec<u16> = seed
        .iter()
        .chain(second.iter())
        .map(Endpoint::port)
        .collect();
    let h = Endpoint::start(1, &network, None, &uplink, mode == "direct").await;
    let original = (h.node.instance_id(), h.node.peer_id(), h.port());
    let ca = h.issue();
    let cb = h.issue();
    assert_ne!(ca.credential_id, cb.credential_id);
    assert_eq!(h.node.credential_snapshots().len(), 2);
    let peers = |i: u8| {
        if mode == "split" {
            vec![uplink[(i - 2) as usize]]
        } else if mode == "dual" {
            vec![h.port(), uplink[0]]
        } else if mode == "direct" || (mode == "mixed" && i == 2) {
            vec![h.port()]
        } else {
            uplink.clone()
        }
    };
    let pa = peers(2);
    let pb = peers(3);
    let fa = Endpoint::start(2, &network, Some(&ca), &pa, false);
    let fb = Endpoint::start(3, &network, Some(&cb), &pb, false);
    let (a, b) = match order {
        "ab" => {
            let a = fa.await;
            ready(&h, &a).await;
            (a, fb.await)
        }
        "ba" => {
            let b = fb.await;
            ready(&h, &b).await;
            (fa.await, b)
        }
        "both" => tokio::join!(fa, fb),
        _ => panic!("unknown order"),
    };
    assert_ne!(a.key, b.key);
    tokio::join!(ready(&h, &a), ready(&h, &b));
    sleep(Duration::from_secs(1)).await;
    h.inspect(&a, "HA").await;
    h.inspect(&b, "HB").await;
    a.inspect(&b, "AB").await;
    b.inspect(&a, "BA").await;
    for (x, expected) in [
        (&a, matches!(mode, "direct" | "dual" | "mixed")),
        (&b, matches!(mode, "direct" | "dual")),
    ] {
        assert_eq!(h.bound(x).await, expected, "unexpected host path");
        assert_eq!(x.bound(&h).await, expected, "unexpected guest path");
    }
    assert_eq!(
        probe(&a, 2, &h, 1, ENTRY, "A-H allowed").await,
        (true, true)
    );
    assert_eq!(
        probe(&b, 3, &h, 1, ENTRY, "B-H allowed").await,
        (true, true)
    );
    let denied = probe(&a, 2, &h, 1, OTHER, "A-H excluded").await;
    let ab = probe(&a, 2, &b, 3, ENTRY, "A-B").await;
    let ba = probe(&b, 3, &a, 2, ENTRY, "B-A").await;
    // Absence of a direct key alone is not positive evidence for a relay path.
    // Validate the actual next hop after the traffic probes as well.
    for (x, expected) in [
        (&a, matches!(mode, "direct" | "dual" | "mixed")),
        (&b, matches!(mode, "direct" | "dual")),
    ] {
        for (from, to) in [(&h, x), (x, &h)] {
            let routes = from.node.route_snapshots().await;
            let r = routes
                .iter()
                .find(|r| r.peer_id == to.node.peer_id())
                .unwrap();
            assert_eq!(
                r.next_hop_peer_id == to.node.peer_id(),
                expected,
                "unexpected next hop"
            );
        }
    }
    let mut l = h.node.data_plane_tcp_bind(ENTRY, WAIT).await.unwrap();
    let mut grants = Grants {
        tokens: [*Uuid::new_v4().as_bytes(), *Uuid::new_v4().as_bytes()],
        rules: [[true, true], [false, true]],
    };
    let mut ax = grants.open(&a, 2, 0, &mut l).await.unwrap();
    let mut ay = grants.open(&a, 2, 1, &mut l).await.unwrap();
    assert!(grants.open(&b, 3, 0, &mut l).await.is_none());
    let mut by = grants.open(&b, 3, 1, &mut l).await.unwrap();
    let (stop, mut done) = tokio::sync::oneshot::channel::<()>();
    let (progress, mut count) = tokio::sync::watch::channel(0u64);
    let continuous = tokio::spawn(async move {
        let mut n = 0;
        loop {
            n += 1;
            exchange(&mut by, n).await;
            progress.send_replace(n);
            tokio::select! {
                _ = &mut done => break,
                _ = sleep(Duration::from_millis(20)) => {}
            }
        }
        n
    });
    count.changed().await.unwrap();
    exchange(&mut ax, 1).await;
    exchange(&mut ay, 1).await;
    // Extend B in place while traffic is active. No visitor restart or new key.
    assert!(
        h.node
            .upsert_credential(CredentialUpsertOptions {
                credential_id: cb.credential_id.clone(),
                credential_secret: cb.secret.clone(),
                groups: vec![],
                allow_relay: false,
                allowed_proxy_cidrs: vec![],
                expiry_unix: cb.expiry_unix + 60,
                reusable: false,
            })
            .unwrap()
    );
    assert!(
        h.node
            .credential_snapshots()
            .iter()
            .any(|c| c.credential_id == cb.credential_id && c.expiry_unix == cb.expiry_unix + 60)
    );
    grants.rules[0][0] = false;
    close(ax).await;
    assert!(grants.open(&a, 2, 0, &mut l).await.is_none());
    exchange(&mut ay, 2).await;
    count.borrow_and_update();
    count.changed().await.unwrap();
    println!("renewed_B=true partial_revoke=true retained_A_Y=true denied_B_X=true");
    grants.rules[0][1] = false;
    close(ay).await;
    assert!(grants.open(&a, 2, 1, &mut l).await.is_none());
    let start = Instant::now();
    assert!(h.node.revoke_credential(&ca.credential_id).unwrap());
    let active = h.node.credential_snapshots();
    assert_eq!(active.len(), 1);
    assert_eq!(active[0].credential_id, cb.credential_id);
    let gone = timeout(WAIT, async {
        while h.sees(&a).await || h.bound(&a).await {
            sleep(Duration::from_millis(50)).await;
        }
    })
    .await
    .is_ok();
    println!(
        "A_host_route_removed={gone} observation_ms={}",
        start.elapsed().as_millis()
    );
    a.node.stop().await;
    let old = Endpoint::start(2, &network, Some(&ca), &pa, false).await;
    sleep(Duration::from_secs(3)).await;
    let route = h.sees(&old).await;
    let (dial, accept) = tokio::join!(
        old.node.data_plane_tcp_connect(addr(1, ENTRY), PROBE),
        timeout(PROBE, l.accept())
    );
    let returned = dial.is_ok() || matches!(accept, Ok(Ok(_)));
    println!("old_A_host_route={route} old_A_connected={returned}");
    count.borrow_and_update();
    count.changed().await.unwrap();
    stop.send(()).unwrap();
    let frames = continuous.await.unwrap();
    assert!(frames >= 3);
    assert!(h.node.is_ready() && h.sees(&b).await);
    assert_eq!(original, (h.node.instance_id(), h.node.peer_id(), h.port()));
    println!("host_stable=true B_ordered_echoes={frames} B_reconnects=0");
    drop((dial, accept, l));
    old.node.stop().await;
    b.node.stop().await;
    h.node.stop().await;
    if let Some(s) = seed {
        s.node.stop().await;
    }
    if let Some(s) = second {
        s.node.stop().await;
    }
    denied == (false, false)
        && ab == (false, false)
        && ba == (false, false)
        && gone
        && !returned
        && !route
}
#[tokio::main(flavor = "multi_thread", worker_threads = 4)]
async fn main() {
    let mode = std::env::args().nth(1).unwrap_or_else(|| "direct".into());
    let order = std::env::args().nth(2).unwrap_or_else(|| "ab".into());
    assert!(matches!(
        mode.as_str(),
        "direct" | "relay" | "mixed" | "dual" | "split" | "rooms"
    ));
    println!("B0 mode={mode} order={order}");
    let ok = timeout(Duration::from_secs(65), scenario(&mode, &order))
        .await
        .expect("lab deadline");
    println!("network_checks={ok}");
    if !ok {
        std::process::exit(2);
    }
}
