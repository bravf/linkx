// Included only inside the upstream udp::client::tests module in a disposable copy.
// Exercise the actual scheduler, retries and session timeouts. All sockets are mocks.
use super::super::{
    UdpHolePunchConnector, UdpHolePunchPeerSource, UdpHolePunchTransportSink, UdpPunchCandidate,
    UdpSymPunchLock,
};
use crate::{
    config::P2pPolicyFlags, connectivity::transport::ConnectedUdpSession,
    foundation::task::ExternalTaskSignal,
};

struct LinkXFixture {
    start: std::time::Instant,
    wake: Arc<ExternalTaskSignal>,
    accepted: tokio::sync::Notify,
    nat: NatType,
}

// The 0.21 baseline has no startup clock. In newer archives the inherent
// ExternalTaskSignal method takes precedence over this test-only fallback.
#[allow(dead_code)]
trait LegacyStartupClock {
    fn linkx_snapshot(&self) -> [u64; 7] { [0; 7] }
}
impl LegacyStartupClock for ExternalTaskSignal {}

#[async_trait]
impl UdpHolePunchPeerSource for LinkXFixture {
    fn local_peer_id(&self) -> PeerId {
        1
    }
    fn p2p_policy_flags(&self) -> P2pPolicyFlags {
        Default::default()
    }
    fn p2p_demand_notify(&self) -> Arc<ExternalTaskSignal> {
        self.wake.clone()
    }
    fn is_local_virtual_ip(&self, _: &IpAddr) -> bool {
        false
    }
    async fn is_easytier_managed_ipv6(&self, _: &std::net::Ipv6Addr) -> bool {
        false
    }
    async fn candidates(&self) -> Vec<UdpPunchCandidate> {
        if self.start.elapsed().as_millis() < 3000 {
            return vec![];
        }
        vec![UdpPunchCandidate {
            peer_id: 2,
            udp_nat_type: NatType::PortRestricted,
            feature_flag: Some(Default::default()),
            has_direct_connection: false,
            has_recent_traffic: false,
        }]
    }
}

#[async_trait]
impl StunInfoProvider for LinkXFixture {
    fn get_stun_info(&self) -> StunInfo {
        StunInfo {
            udp_nat_type: self.nat as i32,
            public_ip: vec!["127.0.0.1".into()],
            ..Default::default()
        }
    }
    async fn get_udp_port_mapping(&self, _: u16) -> anyhow::Result<SocketAddr> {
        Ok(SocketAddr::from(([127, 0, 0, 1], 10000)))
    }
    async fn get_tcp_port_mapping(&self, _: u16) -> anyhow::Result<SocketAddr> {
        unreachable!()
    }
    fn update_stun_info(&self) {}
}

#[async_trait]
impl UdpHolePunchTransportSink for LinkXFixture {
    async fn add_client_transport(
        &self,
        _: ConnectedUdpSession,
        _: url::Url,
    ) -> anyhow::Result<()> {
        self.accepted.notify_one();
        Ok(())
    }
    async fn add_server_transport(
        &self,
        _: ConnectedUdpSession,
        _: url::Url,
    ) -> anyhow::Result<()> {
        unreachable!()
    }
}

async fn linkx_timeline(wake: bool, silent: bool, nat: NatType) {
    let fixture = Arc::new(LinkXFixture {
        nat,
        start: std::time::Instant::now(),
        wake: Default::default(),
        accepted: Default::default(),
    });
    let mut runtime = MockRuntime::new();
    if silent {
        runtime.drop_syn_packets = 10000;
    }
    let runtime = Arc::new(runtime);
    let signal = Arc::new(RecordingSignaling::new(42));
    let engine = UdpHolePunchConnector::new(
        fixture.clone(),
        signal.clone(),
        fixture.clone(),
        runtime.clone(),
        fixture.clone(),
        UdpSymPunchLock::default(),
        Some(fixture.wake.clone()),
    );
    engine.run_as_client();
    let elapsed = || fixture.start.elapsed().as_millis();
    tokio::time::sleep(std::time::Duration::from_millis(3050)).await;
    if wake {
        fixture.wake.notify();
    }
    let mut previous = (0, 0, 0);
    let mut phases = vec![];
    loop {
        let snapshot = (
            signal.listener_requests.lock().await.len(),
            runtime.bind_count.load(Ordering::Relaxed),
            signal.easy_requests.lock().await.len() + signal.hard_requests.lock().await.len(),
        );
        if snapshot != previous {
            phases.push((elapsed(), snapshot));
            previous = snapshot;
        }
        if silent && snapshot.2 > 0 {
            break;
        }
        assert!(elapsed() < 20000, "timeout {phases:?}");
        tokio::select! {
            _ = fixture.accepted.notified() => { assert!(!silent); break; }
            _ = tokio::time::sleep(std::time::Duration::from_millis(10)) => {}
        }
    }
    let end = elapsed();
    let [_, _, scheduled, follow_up, _, _, _] = fixture.wake.as_ref().linkx_snapshot();
    engine.stop().await;
    eprintln!(
        "nat={nat:?} ready_signal={wake} silent={silent} end_ms={end} scheduled_ms={scheduled} follow_up_ms={follow_up} events_ms(listener_calls,binds,specialized_calls)={phases:?}"
    );
    if scheduled != 0 {
        if silent {
            assert!(follow_up >= scheduled && u128::from(follow_up) <= end + 1);
        } else {
            assert_eq!(follow_up, 0);
        }
    }
    if silent {
        assert_eq!(previous.0, 2);
        assert_eq!(previous.2, 1);
    } else {
        assert_eq!(signal.listener_requests.lock().await.len(), 1);
    }
}
#[tokio::test]
async fn linkx_startup_study() {
    tokio::join!(
        linkx_timeline(false, true, NatType::SymmetricEasyInc),
        linkx_timeline(false, true, NatType::SymmetricEasyDec),
        linkx_timeline(false, true, NatType::Symmetric),
        linkx_timeline(false, false, NatType::Symmetric),
        linkx_timeline(true, true, NatType::SymmetricEasyInc),
        linkx_timeline(false, false, NatType::SymmetricEasyInc),
        linkx_timeline(true, false, NatType::SymmetricEasyInc)
    );
}
