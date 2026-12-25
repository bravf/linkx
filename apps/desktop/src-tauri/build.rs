use std::{env, path::PathBuf, process::Command};

fn main() {
    let source = PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../direct");
    println!(
        "cargo:rerun-if-changed={}",
        source.join("../../cloud/directory").display()
    );
    println!(
        "cargo:rerun-if-changed={}",
        source.join("../../cloud/fair").display()
    );
    println!(
        "cargo:rerun-if-changed={}",
        source.join("../../cloud/fabric").display()
    );
    let dest = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    let os = env::var("CARGO_CFG_TARGET_OS").unwrap();
    let arch = env::var("CARGO_CFG_TARGET_ARCH").unwrap();
    let mut flags = format!(
        "-ldflags=-s -w -X main.clientVersion={}",
        env!("CARGO_PKG_VERSION")
    );
    if os == "macos" {
        let file = format!("binaries/linkx-network-{}", env::var("TARGET").unwrap());
        println!("cargo:rerun-if-changed={file}");
        let digest = Command::new("/usr/bin/shasum")
            .args(["-a", "256", &file])
            .output()
            .unwrap();
        assert!(digest.status.success(), "Build the network helper first");
        let text = String::from_utf8(digest.stdout).unwrap();
        let sha = text.split_whitespace().next().unwrap();
        assert_eq!(sha.len(), 64);
        flags.push_str(&format!(" -X main.componentSHA={sha}"));
    }
    println!("cargo:rerun-if-env-changed=LINKX_ET_SHA");
    if let Ok(hash) = env::var("LINKX_ET_SHA") {
        assert!(hash.len() == 64 && hash.bytes().all(|b| b.is_ascii_hexdigit()));
        let prefix = "linkx.local/direct/internal/easytier";
        flags.push_str(&format!(" -X {prefix}.librarySHA={hash}"));
    }
    let mut go = Command::new("go");
    go.current_dir(&source)
        .env("GOOS", if os == "macos" { "darwin" } else { &os })
        .env(
            "GOARCH",
            match arch.as_str() {
                "aarch64" => "arm64",
                "x86_64" => "amd64",
                other => panic!("unsupported architecture {other}"),
            },
        )
        .env("CGO_ENABLED", "1")
        .args([
            "build",
            "-tags=desktop",
            "-buildmode=c-archive",
            "-trimpath",
            &flags,
            "-o",
        ])
        .arg(dest.join("liblinkx_direct.a"))
        .arg(".");
    if os == "windows" && env::var("HOST").unwrap() != env::var("TARGET").unwrap() {
        go.env("CC", "x86_64-w64-mingw32-gcc");
    }
    assert!(
        go.status()
            .expect("Go is required to build LinkX")
            .success(),
        "LinkX engine build failed"
    );
    println!("cargo:rerun-if-changed={}", source.display());
    println!("cargo:rustc-link-search=native={}", dest.display());
    println!("cargo:rustc-link-lib=static=linkx_direct");
    if os == "macos" {
        for framework in [
            "CoreFoundation",
            "CFNetwork",
            "Security",
            "SystemConfiguration",
        ] {
            println!("cargo:rustc-link-lib=framework={framework}");
        }
        println!("cargo:rustc-link-lib=resolv");
    }
    if os == "windows" {
        for lib in [
            "winmm", "ws2_32", "bcrypt", "ntdll", "userenv", "iphlpapi", "crypt32",
        ] {
            println!("cargo:rustc-link-lib={lib}");
        }
    }
    tauri_build::build()
}
