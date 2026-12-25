"""Apply the LinkX build profile to an isolated EasyTier v2.7.2 checkout."""
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
ffi = root / "easytier-contrib/easytier-ffi"
def change(p, old, new):
    original = p.read_text()
    if new in original:
        return
    if original.count(old) != 1:
        raise SystemExit(f"unexpected upstream source in {p}")
    p.write_text(original.replace(old, new))

# The FFI needs its smoltcp stream API only. Do not build the native OS TUN,
# system proxy, KCP, external portal, automatic port mapping or packet gateway.
change(ffi / 'Cargo.toml',
       'easytier = { workspace = true, default-features = true, features = ["tracing-log"] }',
       'easytier = { workspace = true, default-features = false, features = ["tracing-log","management","smoltcp","tcp-hole-punch","ring-crypto","aes-gcm","cli"] }')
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

# Match the pinned revision. Refuse a partial reapplication or mismatched checkout.
import subprocess
patch = pathlib.Path(__file__).with_name('startup.patch').resolve()
if 'fn linkx_startup_v1(' not in (ffi/'src/lib.rs').read_text():
    subprocess.run(['git', 'apply', '--check', str(patch)], cwd=root, check=True)
    subprocess.run(['git', 'apply', str(patch)], cwd=root, check=True)
else:
    udp = root/'easytier-core/src/connectivity/hole_punch/udp/client.rs'
    if 'fn linkx_preflight_ms(' not in udp.read_text():
        delta = patch.with_name('startup-upgrade.patch')
        subprocess.run(['git', 'apply', '--check', str(delta)], cwd=root, check=True)
        subprocess.run(['git', 'apply', str(delta)], cwd=root, check=True)
    subprocess.run(['git', 'apply', '--reverse', '--check', str(patch)], cwd=root, check=True)

# Keep the separate UDP observation patch applicable to 0.22 source archives.
stun = pathlib.Path(__file__).with_name('stun.patch').resolve()
module = root/'easytier-core/src/connectivity/stun/client/linkx.rs'
if module.exists():
    if 'fn linkx_recheck(' not in module.read_text():
        delta = stun.with_name('stun-upgrade.patch')
        subprocess.run(['git', 'apply', '--check', str(delta)], cwd=root, check=True)
        subprocess.run(['git', 'apply', str(delta)], cwd=root, check=True)
    subprocess.run(['git', 'apply', '--reverse', '--check', str(stun)], cwd=root, check=True)
else:
    subprocess.run(['git', 'apply', '--check', str(stun)], cwd=root, check=True)
    subprocess.run(['git', 'apply', str(stun)], cwd=root, check=True)
