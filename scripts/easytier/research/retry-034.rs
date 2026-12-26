// Included in EasyTier's udp::client::tests with the LinkXFixture from startup.rs.
// Suppress mock replies on new sockets until the connector records enough misses.
async fn replay_udp(misses: u64, change: bool) -> [u64; 33] {
    let fixture = Arc::new(LinkXFixture {
        nat: NatType::Symmetric,
        change,
        start: tokio::time::Instant::now(),
        wake: Default::default(),
        accepted: Default::default(),
    });
    let mut runtime = MockRuntime::new();
    runtime.gate = Some((fixture.wake.clone(), misses));
    let signal = Arc::new(RecordingSignaling::new(42));
    let engine = UdpHolePunchConnector::new(
        fixture.clone(),
        signal.clone(),
        fixture.clone(),
        Arc::new(runtime),
        fixture.clone(),
        UdpSymPunchLock::default(),
        Some(fixture.wake.clone()),
    );
    engine.run_as_client();
    let result = tokio::time::timeout(
        std::time::Duration::from_secs(1500),
        fixture.accepted.notified(),
    )
    .await;
    tokio::task::yield_now().await;
    let events = fixture.wake.linkx_events();
    let calls = signal.listener_requests.lock().await.len();
    let specialized = signal.hard_requests.lock().await.len();
    engine.stop().await;
    result.expect("late connection did not arrive");
    for (i, count) in [
        (18, change as u64),
        (19, 1),
        (22, change as u64),
        (24, misses),
        (25, 0),
        (27, 1),
    ] {
        eprintln!(
            "slot={i} count={} last_ms={}",
            events[i] >> 32,
            events[i] as u32
        );
        assert_eq!(events[i] >> 32, count, "slot {i}");
    }
    eprintln!("listener_requests={calls} specialized_requests={specialized}");
    if !change {
        assert_eq!((calls as u64, specialized as u64), (misses + 1, misses / 2));
    }
    events
}

#[tokio::test(start_paused = true)]
async fn linkx_retries_on_one_task() {
    replay_udp(4, false).await;
}

#[tokio::test(start_paused = true)]
async fn linkx_retries_after_long_backoff() {
    let events = replay_udp(44, false).await;
    let gap = events[27] as u32 - events[24] as u32;
    eprintln!("last_gap_ms={gap}");
    assert!((64000..65000).contains(&gap));
}

#[tokio::test(start_paused = true)]
async fn linkx_retries_after_classification() {
    let events = replay_udp(5, true).await;
    assert!((5000..5100).contains(&(events[18] as u32)));
    assert!((20000..20100).contains(&(events[22] as u32)));
    assert_eq!(events[22] as u32, events[19] as u32);
}
