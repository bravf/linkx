// Appended only to the disposable tcp.rs copy. Exercise the original initiator,
// including fallback accept and retry timing. All addresses and delays are synthetic.
#[cfg(test)]
mod linkx_tcp_timing {
    use super::*;
    use crate::{host::testkit::TestTcpSocket, proto::common::StunInfo};
    use std::{future::pending, io, sync::atomic::AtomicUsize};
    use tokio::time::{sleep, timeout};

    #[derive(Default)]
    struct Endpoint {
        signal: Arc<ExternalTaskSignal>,
        rounds: Mutex<Vec<u64>>,
        late_inbound: bool,
        admitted: AtomicUsize,
    }
    struct Listener(bool, AtomicBool);
    struct Exchange;

    #[async_trait]
    impl VirtualTcpListenerFactory for Endpoint {
        type Listener = Listener;
        async fn bind_tcp(&self, _: TcpListenOptions) -> anyhow::Result<Arc<Listener>> {
            Ok(Arc::new(Listener(
                self.late_inbound,
                AtomicBool::new(false),
            )))
        }
    }

    #[async_trait]
    impl VirtualTcpListener for Listener {
        type Socket = TestTcpSocket;
        fn local_addr(&self) -> io::Result<SocketAddr> {
            Ok(SocketAddr::from(([192, 0, 2, 1], 34000)))
        }
        async fn accept(&self) -> io::Result<(TestTcpSocket, SocketAddr)> {
            if !self.0 || self.1.swap(true, Ordering::Relaxed) {
                return pending().await;
            }
            sleep(Duration::from_secs(8)).await;
            Ok((
                TestTcpSocket(tokio::io::duplex(1).0),
                SocketAddr::from(([192, 0, 2, 2], 41000)),
            ))
        }
    }

    #[async_trait]
    impl VirtualTcpSocketFactory for Endpoint {
        type Socket = TestTcpSocket;
        async fn connect_tcp(&self, _: TcpConnectOptions) -> anyhow::Result<TestTcpSocket> {
            if self.rounds.lock().unwrap().len() < 5 {
                return pending().await;
            }
            sleep(Duration::from_millis(200)).await;
            Ok(TestTcpSocket(tokio::io::duplex(1).0))
        }
    }

    #[async_trait]
    impl StunInfoProvider for Endpoint {
        fn get_stun_info(&self) -> StunInfo {
            StunInfo {
                tcp_nat_type: NatType::FullCone as i32,
                ..Default::default()
            }
        }
        async fn get_udp_port_mapping(&self, _: u16) -> anyhow::Result<SocketAddr> {
            unreachable!()
        }
        async fn get_tcp_port_mapping(&self, _: u16) -> anyhow::Result<SocketAddr> {
            self.rounds.lock().unwrap().push(self.signal.linkx_ms());
            sleep(Duration::from_millis(500)).await;
            Ok(SocketAddr::from(([192, 0, 2, 1], 40000)))
        }
        fn update_stun_info(&self) {}
    }

    #[async_trait]
    impl TcpHolePunchRpc for Exchange {
        type Controller = BaseController;
        async fn exchange_mapped_addr(
            &self,
            _: BaseController,
            _: TcpHolePunchRequest,
        ) -> rpc_types::error::Result<TcpHolePunchResponse> {
            sleep(Duration::from_millis(500)).await;
            Ok(TcpHolePunchResponse {
                listener_mapped_addr: Some(SocketAddr::from(([192, 0, 2, 2], 41000)).into()),
            })
        }
    }

    #[async_trait]
    impl TcpHolePunchPeerSource for Endpoint {
        fn local_peer_id(&self) -> PeerId {
            1
        }
        fn p2p_policy_flags(&self) -> P2pPolicyFlags {
            Default::default()
        }
        fn tcp_hole_punching_disabled(&self) -> bool {
            false
        }
        fn p2p_demand_notify(&self) -> Arc<ExternalTaskSignal> {
            self.signal.clone()
        }
        async fn candidates(&self) -> Vec<TcpPunchCandidate> {
            vec![TcpPunchCandidate {
                peer_id: 2,
                tcp_nat_type: NatType::Symmetric,
                feature_flag: Some(Default::default()),
                has_direct_connection: false,
                has_recent_traffic: false,
            }]
        }
        fn rpc_stub(
            &self,
            _: PeerId,
        ) -> Box<dyn TcpHolePunchRpc<Controller = BaseController> + Send + Sync> {
            Box::new(Exchange)
        }
    }

    #[async_trait]
    impl TcpHolePunchTransportSink for Endpoint {
        type ConnectedSocket = TestTcpSocket;
        type AcceptedSocket = TestTcpSocket;
        async fn add_connected_transport(
            &self,
            _: TestTcpSocket,
            _: url::Url,
            _: TcpHolePunchAdmission,
        ) -> Result<(), TcpHolePunchTransportError> {
            self.admitted.fetch_add(1, Ordering::Relaxed);
            Ok(())
        }
        async fn add_accepted_transport(
            &self,
            _: TestTcpSocket,
            _: url::Url,
        ) -> Result<(), TcpHolePunchTransportError> {
            self.admitted.fetch_add(1, Ordering::Relaxed);
            Ok(())
        }
    }

    fn connector(ep: &Arc<Endpoint>) -> Arc<TcpHolePunchConnectorData<Endpoint, Endpoint>> {
        Arc::new(TcpHolePunchConnectorData {
            host: ep.clone(),
            stun: ep.clone(),
            peer_source: ep.clone(),
            transport_sink: ep.clone(),
            socket_context: Default::default(),
            blacklist: TcpHolePunchBlacklist::new(),
        })
    }

    #[tokio::test(start_paused = true)]
    async fn fifth_round() {
        let ep = Arc::new(Endpoint::default());
        let launcher = TcpHolePunchPeerTaskLauncher(connector(&ep));
        sleep(Duration::from_secs(5)).await; // Match observed initial schedule.
        assert_eq!(launcher.collect_peers_need_task().await, vec![2]);
        timeout(Duration::from_secs(100), launcher.launch_task(2).await)
            .await
            .unwrap()
            .unwrap()
            .unwrap();
        let events = ep.signal.linkx_events();
        for (i, count) in [
            (0, 1),
            (1, 1),
            (3, 5),
            (6, 5),
            (8, 5),
            (13, 4),
            (14, 4),
            (28, 1),
            (29, 4),
        ] {
            assert_eq!(events[i] >> 32, count, "slot {i}");
        }
        let rounds = ep.rounds.lock().unwrap();
        let success = events[28] as u32;
        eprintln!(
            "rounds_ms={rounds:?} last_timeout_ms={} success_ms={success}",
            events[14] as u32
        );
        assert_eq!(rounds.len(), 5);
        assert!((6000..6100).contains(&rounds[0]));
        for (pair, delay) in rounds.windows(2).zip([1000, 4000, 8000, 8000]) {
            assert!((14000..14200).contains(&(pair[1] - pair[0] - delay)));
        }
        assert!((84000..85000).contains(&success));
        assert_eq!(ep.admitted.load(Ordering::Relaxed), 1);
    }

    #[tokio::test(start_paused = true)]
    async fn late_inbound_without_route_feedback() {
        // Deliberately omit route feedback so the scheduler cannot cancel the listener.
        let ep = Arc::new(Endpoint {
            late_inbound: true,
            ..Default::default()
        });
        let data = connector(&ep);
        let result = timeout(Duration::from_secs(20), data.do_punch_as_initiator(2))
            .await
            .unwrap();
        let events = ep.signal.linkx_events();
        eprintln!(
            "admitted={} listen_ms={} timeout_ms={}",
            ep.admitted.load(Ordering::Relaxed),
            events[13] as u32,
            events[14] as u32
        );
        assert_eq!(ep.admitted.load(Ordering::Relaxed), 1);
        assert!(result.is_err());
        assert_eq!(events[14] >> 32, 1);
        assert_eq!(events[30] >> 32, 0);
    }
}
