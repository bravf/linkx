# macOS Network Extension signing prerequisites

## Planned distribution path

LinkX is initially intended for direct internal distribution. On macOS, the
Packet Tunnel Provider therefore needs to use the System Extension deployment
path. The App Extension packaging path is limited to Mac App Store distribution
for this provider type.

## What the Apple account is used for

The Packet Tunnel Provider requires the Network Extension entitlement. For a
Developer ID-signed macOS app, the developer team enables the capability for an
explicit App ID, creates and downloads a provisioning profile, and signs the
app with that profile and its associated certificate. The provider entitlement
for the planned direct-distribution path is
`packet-tunnel-provider-systemextension`.

## First check

1. Sign in to the Apple Developer account at `developer.apple.com/account`.
2. Confirm which team is selected and whether the account can open
   **Certificates, Identifiers & Profiles**.
3. If this is a company team, use your own Apple Account as an invited team
   member. Do not share the Account Holder's password or verification codes.
4. Do not create App IDs or profiles yet. The app and extension bundle IDs
   should be fixed in the Xcode project first.

For now, report only whether the account shows a team and whether
**Certificates, Identifiers & Profiles** is available. No password, recovery
code, or signing key is needed for this check.

## Later setup, after bundle IDs are fixed

1. Register explicit App IDs for the LinkX host app and its tunnel provider.
2. Enable **Network Extensions** for the Developer ID-signed app and use the
   system-extension Packet Tunnel entitlement.
3. Create the required Developer ID provisioning profile, download it, and
   install it in Xcode.
4. Configure manual signing and verify the signed entitlements before testing
   installation on the company Mac.

Account membership and macOS device policy solve separate problems. A device
administrator allowing network extensions does not add the entitlement to an
app's signature.
