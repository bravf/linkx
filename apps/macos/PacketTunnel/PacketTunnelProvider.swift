import NetworkExtension

/// Used to validate development signing and embedding before a data plane exists.
final class PacketTunnelProvider: NEPacketTunnelProvider {
    override func startTunnel(
        options: [String: NSObject]?,
        completionHandler: @escaping (Error?) -> Void
    ) {
        // Never install routes or signal a successful connection without an
        // authenticated peer and a working transport.
        completionHandler(NSError(
            domain: "LinkX.PacketTunnel",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "尚未接入已配对的 LinkX 网关。"]
        ))
    }

    override func stopTunnel(
        with reason: NEProviderStopReason,
        completionHandler: @escaping () -> Void
    ) {
        completionHandler()
    }
}
