"""Build two experimental macOS libraries from the same unpacked 0.32.0 sources."""
import os
from pathlib import Path
import shutil
import subprocess
import sys

bundle, out = (Path(arg).resolve() for arg in sys.argv[1:])
if out.is_relative_to(bundle):
    raise SystemExit("output must be outside source bundle")
out.mkdir(parents=True, exist_ok=False)
for tree in ("native", "deps"):
    shutil.copytree(bundle / tree, out / tree, ignore=shutil.ignore_patterns("target", ".git"))
env = dict(os.environ)
env.setdefault("CARGO_TARGET_DIR", str(out / "target"))
env.update(CARGO_PROFILE_RELEASE_LTO="off", CARGO_PROFILE_RELEASE_CODEGEN_UNITS="12",
           CARGO_PROFILE_RELEASE_STRIP="symbols", CARGO_PROFILE_RELEASE_PANIC="abort")
state = out / "native/easytier-contrib/easytier-ffi/src/state.rs"
old = """native_instance_manager_with_runtime(
            runtime.handle().clone(),
        )"""
src = state.read_text()
if src.count(old) != 1 or src.count("native_instance_manager_with_runtime,") != 1:
    raise SystemExit("unexpected FFI initialization")
for variant in ("default", "shared"):
    if variant == "shared":
        state.write_text(src.replace("native_instance_manager_with_runtime,", "native_cli_instance_manager,")
                         .replace(old, 'native_cli_instance_manager(true, 2).expect("lab shared runtime")'))
        # The CLI manager has no stored runtime handle. Keep FFI snapshots on
        # the existing process runtime via the equivalent public async method.
        api = state.with_name("instance_api.rs")
        call = "ffi_context().manager.collect_network_infos_sync()"
        text = api.read_text()
        if text.count(call) != 1:
            raise SystemExit("unexpected FFI snapshot bridge")
        api.write_text(text.replace(call,
            "ffi_context().runtime.block_on(ffi_context().manager.collect_network_infos())"))
    subprocess.run(["cargo", "build", "--locked", "--release", "-j", "5",
                    "-p", "easytier-ffi", "--lib"], cwd=out / "native", env=env, check=True)
    lib = out / f"{variant}.dylib"
    shutil.copy2(Path(env["CARGO_TARGET_DIR"]).resolve() / "release/libeasytier_ffi.dylib", lib)
    subprocess.run(["codesign", "-s", "-", "--force", "--timestamp=none", lib], check=True)
