// Included only in a disposable copy's udp::client::tests module.
#[tokio::test]
async fn linkx_startup_study_ready_before_rpc() {
    let runtime = Arc::new(MockRuntime::new());
    let signaling = Arc::new(RecordingSignaling::new(u32::MAX));
    let client = UdpSymToConePunchClient::new(
        runtime.clone(), signaling.clone(), Arc::new(MockStunInfoProvider::default()),
    );
    client.set_try_direct_connect(false);
    let mut index = 0;
    let attempt = client.do_hole_punching(2, 0, &mut index, NatType::SymmetricEasyInc.into());
    let deliver = async {
        let tid = loop {
            if let Some(hit) = signaling.easy_requests.lock().await.first() {
                break hit.transaction_id;
            }
            tokio::task::yield_now().await;
        };
        let socket = runtime.sockets.lock().unwrap()[0].upgrade().unwrap();
        socket.incoming.lock().unwrap().push_back((
            new_hole_punch_packet(tid, HOLE_PUNCH_PACKET_BODY_LEN).into_bytes().to_vec(),
            SocketAddr::from(([127,0,0,1],30000)),
        ));
        socket.incoming_notify.notify_one();
    };
    let started = std::time::Instant::now();
    let (socket, _) = tokio::time::timeout(std::time::Duration::from_secs(1), async {
        tokio::join!(attempt, deliver)
    }).await.expect("a valid transport must not wait for the stalled RPC");
    assert!(socket.unwrap().is_some());
    assert!(signaling.hard_requests.lock().await.is_empty());
    eprintln!("linkx_ready_with_stalled_rpc_ms={}", started.elapsed().as_millis());
}
