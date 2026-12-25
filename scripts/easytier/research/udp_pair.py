"""Bounded macOS ABI experiment, two transient virtual endpoints on loopback."""
import argparse
import contextlib
import ctypes as c
import hashlib
import pathlib
import secrets
import signal
import socket
import time

if __name__ != '__main__':
    raise ImportError('Run this standalone research fixture as a script')
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('outer', choices=('tcp', 'udp'), help='Loopback carrier for virtual UDP')
outer = parser.parse_args().outer
signal.alarm(30)
lib = pathlib.Path(__file__).resolve().parents[3] / 'target/linkx-0241/mac/LinkX.app/Contents/Resources/libeasytier_ffi.dylib'
if hashlib.sha256(lib.read_bytes()).hexdigest() != '6248f4c692751a0933e8b473665fbed9e5ca8a60a746db914e141b44f4511787':
    raise ValueError('Unexpected library')
L = c.CDLL(str(lib))
U, N, H, B, S, P, R = (c.c_uint64, c.c_uint32, c.c_uint16, c.c_ubyte, c.c_char_p, c.POINTER, c.byref)

class Addr(c.Structure):
    _fields_ = [('family', H), ('port', H), ('address', B * 16)]

class Done(c.Structure):
    _fields_ = [('id', U), ('kind', H), ('status', H)]

def fn(name, *args):
    f = getattr(L, name)
    f.argtypes = args
    return f

# ABI v3, with one outstanding operation per session in this test.
start = fn('run_network_instance', S)
delete = fn('delete_network_instance', P(S), c.c_size_t)
peers = fn('linkx_peer_count', S)
opn = fn('data_plane_session_open', S, P(U))
close = fn('data_plane_session_close', U)
wait = fn('data_plane_completion_wait', U, U)
drain = fn('data_plane_completion_drain', U, P(Done), N)
bind = fn('data_plane_udp_bind_submit', U, H, U, P(U))
bound = fn('data_plane_udp_bind_result_take', U, U, P(U), P(Addr))
send = fn('data_plane_udp_send_submit', U, U, Addr, S, N, P(U))
sent = fn('data_plane_udp_send_result_take', U, U, P(N))
recv = fn('data_plane_udp_receive_submit', U, U, N, P(U))
received = fn('data_plane_udp_receive_result_take', U, U, c.c_void_p, N, P(N), P(Addr), P(c.c_bool))

def check(rc):
    if rc:
        raise RuntimeError(rc)

def complete(s, op):
    d = Done()
    if wait(s, 3000) <= 0 or drain(s, R(d), 1) != 1 or d.id != op.value:
        raise RuntimeError('completion timeout or mismatch')
    check(d.status)


# Unique pair per process. Neither endpoint has a system NIC or public peers.
network = secrets.token_hex(16)
key = secrets.token_hex(16)
with socket.socket(socket.AF_INET, socket.SOCK_DGRAM if outer == 'udp' else socket.SOCK_STREAM) as sock:
    sock.bind(('127.0.0.1', 0))
    port = sock.getsockname()[1]
uri = f'{outer}://127.0.0.1:{port}'

def node(stack, i):
    name = f'lx-{network}-{i}'.encode()
    peer = '' if i == 1 else f'[[peer]]\nuri = "{uri}"'
    cfg = f'''instance_name = "{name.decode()}"
hostname = "linkx-{i}"
ipv4 = "10.144.0.{i}/24"
listeners = {('["'+uri+'"]') if i==1 else '[]'}
stun_servers = []
stun_servers_v6 = []
tcp_stun_servers = []
[network_identity]
network_name = "lx-{network}"
network_secret = "{key}"
{peer}
[secure_mode]
enabled = true
[flags]
no_tun = true
private_mode = true
relay_all_peer_rpc = false
use_smoltcp = true
enable_encryption = true
enable_ipv6 = false
enable_exit_node = false
accept_dns = false
disable_upnp = true
disable_relay_data = true
relay_network_whitelist = ""
disable_kcp_input = true
disable_quic_input = true
p2p_only = true
disable_p2p = true
disable_tcp_hole_punching = true
disable_udp_hole_punching = true
multi_thread = false
'''
    check(start(cfg.encode()))
    stack.callback(delete, (S * 1)(name), 1)
    s = U()
    for _ in range(150):
        if not opn(name, R(s)):
            break
        time.sleep(0.04)
    else:
        raise RuntimeError('startup timeout')
    stack.callback(close, s)
    return (s, name)

def endpoint(node):
    s, name = node
    op, r, a = (U(), U(), Addr())
    check(bind(s, 19438, 3000, R(op)))
    complete(s, op)
    check(bound(s, op, R(r), R(a)))
    if a.family != 4 or a.port != 19438 or bytes(a.address[:4]) != bytes([10, 144, 0, int(name[-1:])]):
        raise ValueError('bind address')
    return (s, r, a)

def transfer(src, dst, payload):
    s, r, a = src
    t, u, b = dst
    write, read = (U(), U())
    check(recv(t, u, 65507, R(read)))
    check(send(s, r, b, payload, len(payload), R(write)))
    complete(s, write)
    n = N()
    check(sent(s, write, R(n)))
    if n.value != len(payload):
        raise ValueError('short write')
    complete(t, read)
    buf = c.create_string_buffer(65507)
    peer, trunc = (Addr(), c.c_bool())
    check(received(t, read, buf, len(buf), R(n), R(peer), R(trunc)))
    if trunc.value or bytes(peer) != bytes(a) or buf.raw[:n.value] != payload:
        raise ValueError('datagram mismatch')


with contextlib.ExitStack() as stack:
    nodes = [node(stack, i) for i in [1, 2]]
    for _ in range(200):
        if all((peers(name) == 1 for s, name in nodes)):
            break
        time.sleep(0.04)
    else:
        raise RuntimeError('pair timeout')
    a, b = map(endpoint, nodes)
    for size in [1, 64, 1200, 1400, 4096, 16384, 0]:
        starttime = time.monotonic()
        for _ in range(10):
            transfer(a, b, secrets.token_bytes(size))
            transfer(b, a, secrets.token_bytes(size))
        print(size, 'bytes, 20/20 checked, %.1f ms total' % ((time.monotonic() - starttime) * 1000), flush=True)
