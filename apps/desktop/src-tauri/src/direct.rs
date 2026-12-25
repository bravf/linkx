use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::ffi::{CStr, CString, c_char};

unsafe extern "C" {
    fn LinkXVerifyEngine() -> std::ffi::c_int;
    fn LinkXCall(input: *const c_char) -> *mut c_char;
    fn LinkXFree(result: *mut c_char);
}

pub(crate) fn verify_engine() -> bool {
    // The Go verifier accepts no input and never reads the device store.
    unsafe { LinkXVerifyEngine() == 1 }
}

#[derive(Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct WebsiteOptions {
    subdomains: bool,
    https: bool,
    http: bool,
    system: bool,
}

#[derive(Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct ShareItem {
    id: String,
    name: String,
    kind: String,
    ip: String,
    domain: String,
    port: u16,
    ports: Vec<u16>,
    protocol: String,
    ping: bool,
    peers: Vec<String>,
    draft: bool,
    website: Option<WebsiteOptions>,
}
#[derive(Deserialize, Serialize)]
#[serde(tag = "action", rename_all = "lowercase", deny_unknown_fields)]
pub(crate) enum Command {
    State {},
    Request {
        id: String,
        message: String,
    },
    Approve {
        id: String,
    },
    Decline {
        id: String,
    },
    Withdraw {
        id: String,
    },
    Block {
        id: String,
    },
    Unblock {
        id: String,
    },
    Syncdevices {},
    Component {
        enabled: bool,
    },
    Network {
        enabled: bool,
    },
    Original {
        peer: String,
        id: String,
        name: String,
        domain: String,
        ip: String,
        port: u16,
        enabled: bool,
    },
    Entry {
        peer: String,
        id: String,
        enabled: bool,
    },
    Check {
        peer: String,
        id: String,
    },
    Receive {
        id: String,
        enabled: bool,
    },
    Rename {
        id: String,
        name: String,
    },
    Enable {
        id: String,
        enabled: bool,
    },
    Forget {
        id: String,
    },
    Order {
        peers: Vec<String>,
    },
    Probegrant {
        id: String,
    },
    Probewebsite {
        domain: String,
        website: WebsiteOptions,
    },
    Batch {
        stamp: String,
        items: Vec<ShareItem>,
    },
    Permissions {
        stamp: String,
        id: String,
        selection: Vec<String>,
    },
    Save {
        #[serde(default, skip_serializing_if = "Option::is_none")]
        website: Option<WebsiteOptions>,
        #[serde(default)]
        kind: String,
        #[serde(default)]
        domain: String,
        #[serde(default)]
        draft: bool,
        id: String,
        name: String,
        ip: String,
        port: u16,
        peers: Vec<String>,
    },
    Toggle {
        id: String,
        enabled: bool,
    },
    Remove {
        id: String,
    },
    Clear {},
}

fn call(request: Value) -> Result<Value, String> {
    let input = CString::new(request.to_string()).map_err(|_| "指令格式错误")?;
    // SAFETY: LinkXCall copies the NUL-terminated string synchronously and
    // returns a fresh C allocation. Copy its JSON before freeing it once.
    let bytes = unsafe {
        let ptr = LinkXCall(input.as_ptr());
        if ptr.is_null() {
            return Err("连接组件没有响应。".into());
        }
        let bytes = CStr::from_ptr(ptr).to_bytes().to_vec();
        LinkXFree(ptr);
        bytes
    };
    serde_json::from_slice(&bytes).map_err(|_| "连接组件返回了无法识别的状态。".into())
}

pub(crate) fn main_only(window: &tauri::WebviewWindow) -> Result<(), String> {
    if window.label() != "main" {
        return Err("此窗口没有设备管理权限".into());
    }
    Ok(())
}

#[tauri::command]
pub(crate) async fn direct(
    window: tauri::WebviewWindow,
    request: Command,
) -> Result<Value, String> {
    main_only(&window)?;
    tauri::async_runtime::spawn_blocking(move || call(json!(request)))
        .await
        .map_err(|_| "无法执行连接操作。".to_owned())?
}

pub(crate) fn shutdown() {
    let _ = call(json!({"action":"shutdown"}));
}

// Only resolve on the sharing machine at the user's request. The editor
// displays all answers and saves exactly one literal, never an implicit range.
#[tauri::command]
pub(crate) async fn resolve_name(
    window: tauri::WebviewWindow,
    name: String,
) -> Result<Vec<String>, String> {
    main_only(&window)?;
    use std::net::ToSocketAddrs;
    if !valid_dns_name(&name) {
        return Err("请填写主机名，不含协议、路径和端口".into());
    }
    tauri::async_runtime::spawn_blocking(move || {
        let addrs = (name.as_str(), 0)
            .to_socket_addrs()
            .map_err(|_| "本机无法解析此域名，请检查 DNS 或 VPN".to_string())?;
        let mut ips = Vec::new();
        for a in addrs {
            let ip = a.ip().to_string();
            if !ips.contains(&ip) {
                ips.push(ip)
            }
            if ips.len() == 32 {
                break;
            }
        }
        if ips.is_empty() {
            Err("域名未返回地址".into())
        } else {
            Ok(ips)
        }
    })
    .await
    .map_err(|_| "解析任务失败".to_string())?
}

fn valid_dns_name(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 253
        && name.bytes().any(|b| b.is_ascii_alphabetic())
        && name.split('.').all(|label| {
            !label.is_empty()
                && label.len() <= 63
                && !label.starts_with('-')
                && !label.ends_with('-')
                && label
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b == b'-')
        })
}

fn destination(s: &Value) -> Result<std::net::SocketAddr, String> {
    use std::net::{IpAddr, Ipv4Addr, SocketAddr};
    if s["protocol"].as_str().is_some_and(|p| !p.is_empty()) {
        return Err("浏览器仅支持 TCP 入口".into());
    }
    if let Some(port) = s["entry"].as_u64().filter(|p| (1..=65535).contains(p)) {
        return Ok(SocketAddr::new(
            IpAddr::V4(Ipv4Addr::LOCALHOST),
            port as u16,
        ));
    }
    let port = s["port"]
        .as_u64()
        .filter(|p| (1..=65535).contains(p))
        .ok_or("无效的端口")?;
    if s["original"] == "ready" {
        let ip = s["originalIP"]
            .as_str()
            .and_then(|v| v.parse::<IpAddr>().ok())
            .ok_or("原地址无效")?;
        if s["domain"].as_str().is_some() {
            if !matches!(ip,IpAddr::V4(v) if matches!(v.octets(),[198,19,1..=254,2..=254])) {
                return Err("域名映射无效".into());
            }
        } else if s["ip"].as_str().and_then(|v| v.parse::<IpAddr>().ok()) != Some(ip) {
            return Err("原地址已变化".into());
        }
        return Ok(SocketAddr::new(ip, port as u16));
    }
    if s["route"] != "ready" {
        return Err("该地址尚未通过此设备接入".into());
    }
    let ip = s["ip"]
        .as_str()
        .and_then(|v| v.parse::<Ipv4Addr>().ok())
        .filter(|ip| ip.is_private())
        .ok_or("无效的共享地址")?;
    Ok(SocketAddr::new(IpAddr::V4(ip), port as u16))
}
fn current_service(peer: &str, id: &str) -> Result<Value, String> {
    let status = call(json!({"action":"state"}))?;
    status["peers"]
        .as_array()
        .and_then(|ps| {
            ps.iter()
                .find(|p| p["id"] == peer && p["status"] == "online" && p["noAccess"] != true)
        })
        .and_then(|p| p["services"].as_array())
        .and_then(|ss| ss.iter().find(|s| s["id"] == id))
        .cloned()
        .ok_or_else(|| "共享已关闭".to_owned())
}
#[tauri::command]
pub(crate) async fn open_service(
    window: tauri::WebviewWindow,
    peer: String,
    id: String,
    https: bool,
) -> Result<(), String> {
    main_only(&window)?;
    let s = current_service(&peer, &id)?;
    let addr = destination(&s)?;
    let scheme = if https { "https" } else { "http" };
    let authority = if let Some(host) = s["domain"].as_str() {
        use std::net::ToSocketAddrs;
        if !valid_dns_name(host) || addr.ip().is_loopback() {
            return Err("独立入口不会修改系统 DNS。请使用保留域名的终端命令。".into());
        }
        let name = host.to_owned();
        let expected = addr.ip();
        let ok = tauri::async_runtime::spawn_blocking(move || {
            (name.as_str(), 0).to_socket_addrs().is_ok_and(|mut list| {
                list.next().is_some_and(|a| a.ip() == expected) && list.all(|a| a.ip() == expected)
            })
        })
        .await
        .unwrap_or(false);
        if !ok {
            return Err("本机解析尚未匹配。请接入原域名，或等待 DNS 缓存刷新后重试。".into());
        }
        format!("{host}:{}", addr.port())
    } else {
        addr.to_string()
    };
    let latest = current_service(&peer, &id)?;
    if destination(&latest)? != addr
        || latest["domain"] != s["domain"]
        || latest["ip"] != s["ip"]
        || latest["port"] != s["port"]
    {
        return Err("共享地址已变更，请重新打开".into());
    }
    open::that(format!("{scheme}://{authority}/")).map_err(|_| "无法打开默认浏览器".into())
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn website_commands_accept_only_local_choices() {
        let mut request = json!({"action":"probewebsite","domain":"example.com","website":{"https":true,"http":false,"system":true,"subdomains":true}});
        let cmd = serde_json::from_value::<Command>(request.clone()).unwrap();
        assert_eq!(json!(cmd), request);
        request["website"]["proxy"] = json!("not-allowed");
        assert!(serde_json::from_value::<Command>(request).is_err());
        let old = json!({"action":"save","id":"","ip":"10.0.0.2","port":80,"name":"site","peers":["peer"]});
        let cmd = serde_json::from_value::<Command>(old).unwrap();
        assert!(json!(cmd).get("website").is_none());
    }

    #[test]
    fn share_batch_roundtrip() {
        let req = json!({"action":"batch","stamp":"s","items":[{"id":"","name":"office","kind":"service","ip":"10.1.2.3","port":80,"ports":[80,443],"protocol":"both","ping":false,"domain":"","peers":["peer"],"draft":false}]});
        let cmd = serde_json::from_value::<Command>(req.clone()).unwrap();
        assert_eq!(json!(cmd)["items"][0]["protocol"], "both");
        assert!(
            destination(&json!({"route":"ready","ip":"192.168.1.109","port":443,"protocol":"udp"}))
                .is_err()
        );
    }

    #[test]
    fn only_accept_async_enrollment() {
        let request = json!({"action":"request","id":"123456789","message":"家里的电脑"});
        let cmd = serde_json::from_value::<Command>(request.clone()).unwrap();
        assert_eq!(json!(cmd), request);
        for action in ["invite", "join", "cancel", "confirm"] {
            assert!(serde_json::from_value::<Command>(json!({"action":action})).is_err());
        }
    }

    #[test]
    fn validate_commands_and_urls() {
        assert!(valid_dns_name("git.office.internal"));
        assert_eq!(destination(&json!({"original":"ready","originalIP":"2001:db8::4","ip":"2001:db8::4","port":443})).unwrap().to_string(),"[2001:db8::4]:443");
        assert!(destination(&json!({"original":"ready","originalIP":"203.0.113.4","ip":"203.0.113.3","port":443})).is_err());
        assert!(destination(&json!({"original":"ready","originalIP":"198.19.20.40","domain":"demo.office.test","port":443})).is_ok());
        assert!(destination(&json!({"original":"failed","originalIP":"198.19.20.40","domain":"demo.office.test","port":443})).is_err());
        assert!(serde_json::from_str::<Command>(r#"{"action":"original","peer":"p","id":"svc","name":"web","domain":"dev.office.test","ip":"::1","port":443,"enabled":true}"#).is_ok());
        for bad in [
            "a@b",
            "https://test",
            "bad name",
            "x..y",
            "-dash",
            "127.0.0.1",
            "bad:80",
        ] {
            assert!(!valid_dns_name(bad));
        }
        assert_eq!(
            destination(&json!({"route":"endpoint","ip":"203.0.113.1","entry":49345}))
                .unwrap()
                .to_string(),
            "127.0.0.1:49345"
        );
        assert!(destination(&json!({"route":"endpoint","entry":65536})).is_err());
        assert!(
            serde_json::from_str::<Command>(
                r#"{"action":"entry","id":"test","peer":"peer","enabled":true}"#
            )
            .is_ok()
        );
        assert!(serde_json::from_str::<Command>(r#"{"action":"shutdown"}"#).is_err());
        assert!(serde_json::from_str::<Command>(r#"{"action":"invite","extra":true}"#).is_err());
        assert!(destination(&json!({"route":"ready","ip":"192.168.1.109","port":443})).is_ok());
        for bad in ["127.0.0.1", "8.8.8.8", "192.168.1.109@host"] {
            assert!(destination(&json!({"route":"ready","ip":bad,"port":443})).is_err())
        }
        assert!(destination(&json!({"route":"local","ip":"10.0.0.1","port":80})).is_err());
    }
}
