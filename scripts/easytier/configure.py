"""Apply the LinkX build profile to an isolated EasyTier v2.7.2 checkout."""
import hashlib
import subprocess
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
ffi = root / "easytier-contrib/easytier-ffi"

# Guard the pinned Rust sources even in exported trees without a Git index.
# Both pristine and completely configured trees are accepted. Never layer
# the new profile over an old fork or a partly applied set of changes.
def source_digest(root):
    digest = hashlib.sha256()
    for tree in ("easytier-core/src", "easytier-contrib/easytier-ffi/src"):
        for p in sorted((root / tree).rglob("*.rs")):
            digest.update(p.relative_to(root).as_posix().encode() + b"\0")
            digest.update(hashlib.sha256(p.read_bytes()).digest())
    return digest.hexdigest()

pristine = "9ca5a74519d5ca8ea925353c7eeb542667277e3520d1b86d57906a5bc3057337"
previous = "fde23298662729c6e973bb54ca0c2f83290c3d44d64ab42341964b9ffbb05f08"
configured = "feabf475e5a2f527635ee0fd807100dd7eeb8ae2fb34ddc4991562e35eb496ba"
original_digest = source_digest(root)
if original_digest not in (pristine, previous, configured):
    raise SystemExit("Unexpected EasyTier source. Use a clean v2.7.2 checkout.")

def change(p, old, new):
    original = p.read_text()
    if new in original:
        return
    if original.count(old) != 1:
        raise SystemExit(f"unexpected upstream source in {p}")
    p.write_text(original.replace(old, new))

# The FFI needs its smoltcp stream API only. Do not build the native OS TUN,
# system proxy, KCP, external portal or packet gateway. Keep upstream UDP port mapping.
change(ffi / 'Cargo.toml',
       'easytier = { workspace = true, default-features = true, features = ["tracing-log"] }',
       'easytier = { workspace = true, default-features = false, features = ["tracing-log","management","smoltcp","tcp-hole-punch","upnp","ring-crypto","aes-gcm","cli"] }')
change(root / 'easytier-core/src/instance/config.rs', 'packet_proxy: host.proxy_enabled,',
       'packet_proxy: false, // LinkX grants are enforced by the Go service endpoint.')
change(ffi / 'src/lib.rs', 'mod config_server;', '''mod config_server;

// LinkX distribution marker. Reject stock builds which can proxy host ports.
#[unsafe(no_mangle)]
pub extern "C" fn linkx_stream_only_v3() -> u32 { 3 }
''')
change(root/'easytier-core/src/instance/config.rs', 'gateway: host.gateway_enabled,',
       'gateway: false, // No SOCKS or raw port forwarding in LinkX.')
# No WinDivert or Win7 compatibility shim is needed for LinkX's stream-only build.
change(root/'easytier/Cargo.toml', 'windivert = { ', 'windivert = { optional = true, ')
for p in (root/'easytier/build/main.rs', ffi/'build.rs'):
    change(p, 'if target_os == "windows" &&', 'if std::env::var("CARGO_CFG_TARGET_ENV").as_deref() == Ok("msvc") && target_os == "windows" &&')
# Only the C facade exports a DLL. Linking the Rust core as a separate
# cdylib also exceeds the Windows PE ordinal range in MinGW debug builds.
change(root/'easytier-core/Cargo.toml', 'crate-type = ["rlib", "cdylib"]', 'crate-type = ["rlib"]')
change(root/'easytier-core/src/gateway/dataplane/mod.rs',
       'TcpListenOptions::port_lease("0.0.0.0:0".parse().unwrap())',
       'TcpListenOptions::port_lease("127.0.0.1:0".parse().unwrap())')
# The private coordinator connector dials a loopback listener. Binding
# it to a physical source can fail before any LinkX request is sent. Leave
# interface selection for other destinations and all P2P probes unchanged.
change(root/'easytier-core/src/connectivity/manual/mod.rs',
       'let bind_addrs = if data.options.bind_device',
       """let bind_addrs = if !remote_addr.ip().is_loopback()
                    && data.options.bind_device""")
# Query the port actually bound by the private discovery instance. Never
# forward a peer-provided destination or reserve and re-open a free port.
change(ffi/'src/lib.rs', 'mod data_plane;', '''mod data_plane;

#[unsafe(no_mangle)]
pub unsafe extern "C" fn linkx_seed_port(name: *const std::ffi::c_char) -> i32 {
    if name.is_null() { return 0; }
    let Ok(name) = unsafe { std::ffi::CStr::from_ptr(name) }.to_str() else { return 0; };
    if !name.starts_with("lx-") || !name.ends_with("-3") { return 0; }
    let Ok(Some(id)) = state::resolve_instance_id_by_name(name) else { return 0; };
    let Some(node) = state::ffi_context().manager.instance(id) else { return 0; };
    node.running_listeners().iter()
        .find(|url| url.scheme() == "tcp" && url.host_str() == Some("127.0.0.1"))
        .and_then(|url| url.port()).unwrap_or_default() as i32
}
''')
if 'fn linkx_peer_count(' not in (ffi/'src/lib.rs').read_text():
    change(ffi/'src/lib.rs', 'mod instance_api;', '''mod instance_api;

// Count actual connected peers without serializing node data or keys.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn linkx_peer_count(name: *const std::ffi::c_char) -> i32 {
    if name.is_null() { return -1; }
    let Ok(name) = unsafe { std::ffi::CStr::from_ptr(name) }.to_str() else { return -1; };
    let Ok(Some(id)) = state::resolve_instance_id_by_name(name) else { return -1; };
    let ctx = state::ffi_context();
    let Some(node) = ctx.manager.instance(id) else { return -1; };
    ctx.runtime.block_on(node.peer_snapshots()).iter()
        .filter(|p| !p.conns.is_empty()).count() as i32
}
''')

# Diagnostics only record milestones. No changes to STUN, candidate
# selection, task scheduling, notification, or transport retry policy.
if original_digest == pristine:
    patch = pathlib.Path(__file__).with_name("diagnostics.patch").resolve()
    subprocess.run(["patch", "-f", "-p1", "-i", str(patch)], cwd=root, check=True)
if original_digest != configured:
    if source_digest(root) != previous:
        raise SystemExit("Unexpected base for LinkX diagnostics")
    patch = pathlib.Path(__file__).with_name("events.patch").resolve()
    subprocess.run(["patch", "-f", "-p1", "-i", str(patch)], cwd=root, check=True)
if source_digest(root) != configured:
    raise SystemExit("Unexpected EasyTier source after applying LinkX profile")
