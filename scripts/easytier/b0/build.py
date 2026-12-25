"""Build the B0 native harness from local snapshots in a new scratch directory."""
import argparse
import hashlib
import os
from pathlib import Path
import shutil
import subprocess

HERE = Path(__file__).resolve().parent
FFI = Path("easytier-contrib/easytier-ffi")
PIN = {
    "upstream": "9ca5a74519d5ca8ea925353c7eeb542667277e3520d1b86d57906a5bc3057337",
    "linkx": "feabf475e5a2f527635ee0fd807100dd7eeb8ae2fb34ddc4991562e35eb496ba",
}
KCP = {
    "ikcp.c": "dfd4a9a1c0c928238b10be2b0f10d178b314bccc67ca577f9da8455a1fa0b77d",
    "ikcp.h": "531991aa43f1055d6e9ddf233214bce9e66d63fd55fe95b55a65f295252f6692",
}


def verify(root, profile):
    digest = hashlib.sha256()
    for tree in ("easytier-core/src", FFI / "src"):
        for src in sorted((root / tree).rglob("*.rs")):
            digest.update(src.relative_to(root).as_posix().encode() + b"\0")
            digest.update(hashlib.sha256(src.read_bytes()).digest())
    if digest.hexdigest() != PIN[profile]:
        raise SystemExit(f"Unexpected {profile} core/FFI sources")


def prepare(bundle, out, upstream, kcp):
    verify(bundle / "native", "linkx")
    profile = "upstream" if upstream else "linkx"
    if upstream:
        verify(upstream, profile)
        if not kcp:
            raise SystemExit("--upstream requires --kcp with the pinned KCP sources")
    if out.is_relative_to(bundle):
        raise SystemExit("Use a scratch directory outside the source bundle")
    out.mkdir(parents=True, exist_ok=False)
    root = out / "native"
    for folder in ("native", "deps"):
        shutil.copytree(bundle / folder, out / folder,
                        ignore=shutil.ignore_patterns(".git", "target"))
    if upstream:
        # Retain the portable lockfile, vendored dependency paths and rlib packaging.
        for crate in ("easytier-core", "easytier", FFI):
            shutil.rmtree(root / crate / "src")
            shutil.copytree(upstream / crate / "src", root / crate / "src")
        shutil.copyfile(upstream / FFI / "Cargo.toml", root / FFI / "Cargo.toml")
        vendor = out / "deps/kcp-sys-a83d0952c4b0e9ebf64264f1ea50342141dd71ce/kcp"
        vendor.mkdir(exist_ok=True)
        for filename, expected in KCP.items():
            data = (kcp / filename).read_bytes()
            if hashlib.sha256(data).hexdigest() != expected:
                raise SystemExit(f"Unexpected {filename}")
            (vendor / filename).write_bytes(data)
    verify(root, profile)
    dest = root / FFI / "src/bin/linkx_b0.rs"
    dest.parent.mkdir(exist_ok=True)
    shutil.copyfile(HERE / dest.name, dest)
    return root


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bundle", type=Path, help="unpacked LinkX-EasyTier 0.32.0")
    parser.add_argument("out", type=Path, help="new, disposable build directory")
    parser.add_argument("--upstream", type=Path, help="pristine EasyTier v2.7.2")
    parser.add_argument("--kcp", type=Path, help="skywind3000/kcp at 32da082e")
    args = parser.parse_args()
    out = args.out.resolve()
    root = prepare(args.bundle.resolve(), out, args.upstream, args.kcp)
    env = dict(os.environ)
    env.setdefault("CARGO_TARGET_DIR", str(out / "target"))
    env.update(CARGO_PROFILE_RELEASE_LTO="off", CARGO_PROFILE_RELEASE_STRIP="symbols",
               CARGO_PROFILE_RELEASE_CODEGEN_UNITS="12", CARGO_PROFILE_RELEASE_PANIC="abort")
    subprocess.run(["cargo", "build", "--release", "--locked", "-j", "5",
                    "-p", "easytier-ffi", "--bin", "linkx_b0"], cwd=root, env=env, check=True)
    binary = "linkx_b0.exe" if os.name == "nt" else "linkx_b0"
    shutil.copy2(root / env["CARGO_TARGET_DIR"] / "release" / binary, out / binary)
    print(out / binary)


if __name__ == "__main__":
    main()
