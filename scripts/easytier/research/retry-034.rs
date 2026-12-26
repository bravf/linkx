// Included in EasyTier's udp::client::tests with the LinkXFixture from startup.rs.
// No live sockets. Suppress mock replies until the connector records four misses.
#[tokio::test]
async fn linkx_retries_on_one_task() {
    let fixture = Arc::new(LinkXFixture {
        nat: NatType::Symmetric,
        start: std::time::Instant::now(),
        wake: Default::default(),
        accepted: Default::default(),
    });
    let mut runtime = MockRuntime::new();
    runtime.gate = Some(fixture.wake.clone());
    let signal = Arc::new(RecordingSignaling::new(42));
    let engine = UdpHolePunchConnector::new(
        fixture.clone(), signal.clone(), fixture.clone(), Arc::new(runtime),
        fixture.clone(), UdpSymPunchLock::default(), Some(fixture.wake.clone()),
    );
    engine.run_as_client();
    let result = tokio::time::timeout(
        std::time::Duration::from_secs(100), fixture.accepted.notified(),
    ).await;
    tokio::task::yield_now().await;
    let events = fixture.wake.linkx_events();
    let calls = signal.listener_requests.lock().await.len();
    let specialized = signal.hard_requests.lock().await.len();
    engine.stop().await;
    result.expect("late connection did not arrive");
    for (i, count) in [(19, 1), (24, 4), (25, 0), (27, 1)] {
        eprintln!("slot={i} count={} last_ms={}", events[i] >> 32, events[i] as u32);
        assert_eq!(events[i] >> 32, count, "slot {i}");
    }
    eprintln!("listener_requests={calls} specialized_requests={specialized}");
    assert_eq!((calls, specialized), (5, 2));
}
