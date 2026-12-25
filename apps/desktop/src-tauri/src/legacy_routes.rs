#![allow(dead_code, unused_imports)]
use std::{
    collections::HashSet,
    fs::{self, OpenOptions},
    io::Write,
    net::IpAddr,
    path::PathBuf,
    str::FromStr,
    sync::{Mutex, MutexGuard},
};

use ipnet::IpNet;
use linkx_core::{RouteMatch, RouteTable, Site};
use serde::{Deserialize, Serialize};
use tauri::{Manager, State};

const CONFIG_VERSION: u32 = 1;

#[derive(Clone, Debug, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
struct SiteConfig {
    id: String,
    name: String,
    description: String,
    networks: Vec<String>,
    enabled: bool,
    tint: String,
    #[serde(default = "legacy_site_is_demo")]
    is_demo: bool,
}

fn legacy_site_is_demo() -> bool {
    true
}

#[derive(Clone, Debug, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
struct AppConfig {
    version: u32,
    local_networks: Vec<String>,
    sites: Vec<SiteConfig>,
}

impl Default for AppConfig {
    fn default() -> Self {
        Self {
            version: CONFIG_VERSION,
            local_networks: vec!["192.168.1.0/24".to_owned()],
            sites: vec![
                SiteConfig {
                    id: "home-b".to_owned(),
                    name: "房子 B".to_owned(),
                    description: "家庭网络 · 共享网段".to_owned(),
                    networks: vec!["192.168.0.0/24".to_owned()],
                    enabled: true,
                    tint: "blue".to_owned(),
                    is_demo: true,
                },
                SiteConfig {
                    id: "home-c".to_owned(),
                    name: "房子 C".to_owned(),
                    description: "家庭网络 · 共享设备".to_owned(),
                    networks: vec![
                        "192.168.0.0/24".to_owned(),
                        "192.168.0.109/32".to_owned(),
                        "10.42.0.0/16".to_owned(),
                    ],
                    enabled: true,
                    tint: "violet".to_owned(),
                    is_demo: true,
                },
            ],
        }
    }
}

impl AppConfig {
    fn validate(&self) -> Result<(), String> {
        if self.version != CONFIG_VERSION {
            return Err(format!(
                "配置版本 {} 暂不支持，当前支持版本 {}。",
                self.version, CONFIG_VERSION
            ));
        }

        for network in &self.local_networks {
            IpNet::from_str(network).map_err(|_| format!("本地网络地址无效：{network}"))?;
        }

        let mut ids = HashSet::new();
        for site in &self.sites {
            if site.id.trim().is_empty() || !ids.insert(site.id.as_str()) {
                return Err("站点 ID 不能为空，且必须唯一。".to_owned());
            }
            if site.name.trim().is_empty() {
                return Err("站点名称不能为空。".to_owned());
            }
            for network in &site.networks {
                IpNet::from_str(network)
                    .map_err(|_| format!("站点“{}”的网络地址无效：{network}", site.name))?;
            }
        }
        Ok(())
    }

    fn route_table(&self) -> RouteTable {
        let local_networks = self
            .local_networks
            .iter()
            .map(|network| IpNet::from_str(network).expect("configuration was validated"))
            .collect();
        let sites = self
            .sites
            .iter()
            .map(|site| Site {
                id: site.id.clone(),
                name: site.name.clone(),
                enabled: site.enabled,
                networks: site
                    .networks
                    .iter()
                    .map(|network| IpNet::from_str(network).expect("configuration was validated"))
                    .collect(),
            })
            .collect();

        RouteTable {
            local_networks,
            sites,
        }
    }
}

struct ConfigStore {
    path: PathBuf,
    config: Mutex<AppConfig>,
}

impl ConfigStore {
    fn load(path: PathBuf) -> Result<Self, String> {
        let parent = path
            .parent()
            .ok_or_else(|| "配置文件路径无效。".to_owned())?;
        fs::create_dir_all(parent).map_err(|error| format!("无法创建配置目录：{error}"))?;

        let config = match fs::read(&path) {
            Ok(bytes) => serde_json::from_slice::<AppConfig>(&bytes)
                .map_err(|error| format!("无法读取 LinkX 配置：{error}"))?,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => AppConfig::default(),
            Err(error) => return Err(format!("无法读取 LinkX 配置：{error}")),
        };
        config.validate()?;

        let store = Self {
            path,
            config: Mutex::new(config.clone()),
        };
        if !store.path.exists() {
            store.persist(&config)?;
        }
        Ok(store)
    }

    fn lock(&self) -> Result<MutexGuard<'_, AppConfig>, String> {
        self.config
            .lock()
            .map_err(|_| "LinkX 配置暂时不可用。".to_owned())
    }

    // Keep edits and the atomic file replacement under one lock so simultaneous
    // changes cannot overwrite each other or race on the temporary path.
    fn update<T>(
        &self,
        edit: impl FnOnce(&mut AppConfig) -> Result<T, String>,
    ) -> Result<T, String> {
        let mut current = self.lock()?;
        let mut next = current.clone();
        let result = edit(&mut next)?;
        next.validate()?;
        self.persist(&next)?;
        *current = next;
        Ok(result)
    }

    fn persist(&self, config: &AppConfig) -> Result<(), String> {
        let bytes = serde_json::to_vec_pretty(config)
            .map_err(|error| format!("无法序列化 LinkX 配置：{error}"))?;
        let temporary_path = self.path.with_extension("json.tmp");
        let mut file = OpenOptions::new()
            .create(true)
            .truncate(true)
            .write(true)
            .open(&temporary_path)
            .map_err(|error| format!("无法写入 LinkX 配置：{error}"))?;
        file.write_all(&bytes)
            .and_then(|()| file.sync_all())
            .map_err(|error| format!("无法写入 LinkX 配置：{error}"))?;
        fs::rename(&temporary_path, &self.path)
            .map_err(|error| format!("无法保存 LinkX 配置：{error}"))?;
        Ok(())
    }
}

#[derive(Clone, Debug, Serialize)]
#[serde(rename_all = "camelCase")]
struct SiteView {
    id: String,
    name: String,
    description: String,
    networks: Vec<String>,
    enabled: bool,
    tint: String,
    is_demo: bool,
}

impl From<&SiteConfig> for SiteView {
    fn from(site: &SiteConfig) -> Self {
        Self {
            id: site.id.clone(),
            name: site.name.clone(),
            description: if site.is_demo {
                "家庭网络 · 路由模拟".into()
            } else {
                site.description.clone()
            },
            networks: site
                .networks
                .iter()
                .map(|value| {
                    let network = value.parse::<IpNet>().expect("configuration was validated");
                    if network.prefix_len() == network.max_prefix_len() {
                        network.addr().to_string()
                    } else {
                        network.trunc().to_string()
                    }
                })
                .collect(),
            enabled: site.enabled,
            tint: site.tint.clone(),
            is_demo: site.is_demo,
        }
    }
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct RoutePreview {
    destination: String,
    kind: String,
    site_id: Option<String>,
    site_name: Option<String>,
    detail: String,
}

fn apply_site_order(config: &AppConfig, site_ids: &[String]) -> Result<AppConfig, String> {
    if site_ids.len() != config.sites.len() {
        return Err("站点顺序不完整，请重新加载站点列表。".to_owned());
    }

    let requested_ids: HashSet<&str> = site_ids.iter().map(String::as_str).collect();
    let existing_ids: HashSet<&str> = config.sites.iter().map(|site| site.id.as_str()).collect();
    if requested_ids.len() != site_ids.len() || requested_ids != existing_ids {
        return Err("站点顺序包含重复或未知的站点。".to_owned());
    }

    let mut next = config.clone();
    next.sites = site_ids
        .iter()
        .map(|id| {
            config
                .sites
                .iter()
                .find(|site| site.id == *id)
                .cloned()
                .expect("site IDs were validated")
        })
        .collect();
    Ok(next)
}

fn normalize_networks(networks: &[String]) -> Result<Vec<String>, String> {
    let mut normalized_networks = Vec::new();
    let mut seen = HashSet::new();
    for value in networks.iter().map(|s| s.trim()).filter(|s| !s.is_empty()) {
        let network = value
            .parse::<IpAddr>()
            .map(IpNet::from)
            .or_else(|_| value.parse::<IpNet>())
            .map_err(|_| format!("无效的 IP 或网段“{value}”。请填写单个 IP 或 CIDR 网段。"))?
            .trunc();
        if seen.insert(network) {
            normalized_networks.push(network.to_string());
        }
    }
    Ok(normalized_networks)
}

fn apply_add_site(
    config: &AppConfig,
    name: &str,
    networks: &[String],
) -> Result<AppConfig, String> {
    let name = name.trim();
    if name.is_empty() {
        return Err("请填写站点名称。".to_owned());
    }
    if name.chars().count() > 64 {
        return Err("站点名称不能超过 64 个字符。".to_owned());
    }

    let normalized_networks = normalize_networks(networks)?;

    let id_base = format!(
        "site-{:x}",
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_nanos()
    );
    let mut id = id_base.clone();
    let mut suffix = 1_u64;
    while config.sites.iter().any(|site| site.id == id) {
        id = format!("{id_base}-{suffix}");
        suffix += 1;
    }

    let mut next = config.clone();
    next.sites.push(SiteConfig {
        id,
        name: name.to_owned(),
        description: format!("本机站点配置 · {name}"),
        networks: normalized_networks,
        enabled: true,
        tint: "blue".to_owned(),
        is_demo: false,
    });
    next.validate()?;
    Ok(next)
}

fn preview(config: &AppConfig, destination: IpAddr) -> RoutePreview {
    let routes = config.route_table();
    let mut result = RoutePreview {
        destination: destination.to_string(),
        kind: "direct".into(),
        site_id: None,
        site_name: None,
        detail: "没有匹配的共享地址，沿用系统路由。".into(),
    };
    match routes.resolve(destination) {
        RouteMatch::Local(network) => {
            result.kind = "local".into();
            result.detail = format!("命中模拟本地网段 {}，本地优先。", network.trunc());
        }
        RouteMatch::Direct => {}
        RouteMatch::Site { site, network } => {
            result.kind = "site".into();
            result.site_id = Some(site.id.clone());
            result.site_name = Some(site.name.clone());
            result.detail = if network.prefix_len() == network.max_prefix_len() {
                format!("精确匹配 {destination}，优先于网段。同级按站点顺序选择。")
            } else {
                format!(
                    "匹配共享网段 {}。没有单个 IP 匹配，按站点顺序选择。",
                    network.trunc()
                )
            };
        }
    }
    result
}

#[tauri::command]
fn get_sites(store: State<'_, ConfigStore>) -> Result<Vec<SiteView>, String> {
    Ok(store.lock()?.sites.iter().map(SiteView::from).collect())
}

#[tauri::command]
fn set_site_order(site_ids: Vec<String>, store: State<'_, ConfigStore>) -> Result<(), String> {
    store.update(|config| {
        *config = apply_site_order(config, &site_ids)?;
        Ok(())
    })
}

fn find_site<'a>(config: &'a mut AppConfig, id: &str) -> Result<&'a mut SiteConfig, String> {
    config
        .sites
        .iter_mut()
        .find(|site| site.id == id)
        .ok_or_else(|| "没有找到该站点。".to_owned())
}

#[tauri::command]
fn set_site_enabled(
    site_id: String,
    enabled: bool,
    store: State<'_, ConfigStore>,
) -> Result<(), String> {
    store.update(|config| {
        find_site(config, &site_id)?.enabled = enabled;
        Ok(())
    })
}

#[tauri::command]
fn set_site_networks(
    site_id: String,
    networks: Vec<String>,
    store: State<'_, ConfigStore>,
) -> Result<SiteView, String> {
    store.update(|config| {
        let site = find_site(config, &site_id)?;
        site.networks = normalize_networks(&networks)?;
        Ok(SiteView::from(&*site))
    })
}

#[tauri::command]
fn get_local_networks(store: State<'_, ConfigStore>) -> Result<Vec<String>, String> {
    Ok(store.lock()?.local_networks.clone())
}

#[tauri::command]
fn set_local_networks(
    networks: Vec<String>,
    store: State<'_, ConfigStore>,
) -> Result<Vec<String>, String> {
    store.update(|config| {
        config.local_networks = normalize_networks(&networks)?;
        Ok(config.local_networks.clone())
    })
}

#[tauri::command]
fn add_site(
    name: String,
    networks: Vec<String>,
    store: State<'_, ConfigStore>,
) -> Result<SiteView, String> {
    store.update(|config| {
        *config = apply_add_site(config, &name, &networks)?;
        Ok(SiteView::from(config.sites.last().expect("added site")))
    })
}

#[tauri::command]
fn inspect_destination(
    destination: String,
    store: State<'_, ConfigStore>,
) -> Result<RoutePreview, String> {
    let destination = IpAddr::from_str(&destination)
        .map_err(|_| "请输入有效的 IPv4 或 IPv6 地址。".to_owned())?;
    let config = store.lock()?;
    Ok(preview(&config, destination))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn demo_config() -> AppConfig {
        AppConfig::default()
    }

    #[test]
    fn allowlist_accepts_single_addresses_and_deduplicates_explicit_hosts() {
        let config = apply_add_site(
            &demo_config(),
            "Test",
            &[
                "192.168.1.109".into(),
                "192.168.1.109/32".into(),
                "fd00::1".into(),
                "fd00::1/128".into(),
                "192.168.1.0/24".into(),
            ],
        )
        .unwrap();
        let added = config.sites.last().unwrap();
        assert_eq!(
            added.networks,
            ["192.168.1.109/32", "fd00::1/128", "192.168.1.0/24"]
        );
        assert_eq!(
            SiteView::from(added).networks,
            ["192.168.1.109", "fd00::1", "192.168.1.0/24"]
        );
    }

    #[test]
    fn empty_site_is_valid_and_never_claims_destinations() {
        let config = apply_add_site(&demo_config(), "Empty", &[]).unwrap();
        assert!(config.sites.last().unwrap().networks.is_empty());
        assert_eq!(
            preview(&config, "203.0.113.7".parse().unwrap()).kind,
            "direct"
        );
    }

    #[test]
    fn preview_explains_exact_match_and_local_override() {
        let mut config = demo_config();
        config.local_networks.clear();
        config.sites[0].networks = vec!["192.168.1.0/24".into()];
        config.sites[1].networks = normalize_networks(&["192.168.1.109".into()]).unwrap();
        let addr = "192.168.1.109".parse().unwrap();
        let exact = preview(&config, addr);
        assert_eq!(exact.site_id.as_deref(), Some("home-c"));
        assert!(exact.detail.contains("精确匹配 192.168.1.109"));
        config.local_networks.push("192.168.1.0/24".into());
        assert_eq!(preview(&config, addr).kind, "local");
        config.local_networks.clear();
        config.sites[1].networks.clear();
        let subnet = preview(&config, addr);
        assert_eq!(subnet.site_id.as_deref(), Some("home-b"));
        assert!(subnet.detail.contains("共享网段 192.168.1.0/24"));
    }

    #[test]
    fn local_network_takes_precedence() {
        let result = preview(&demo_config(), IpAddr::from_str("192.168.1.1").unwrap());
        assert_eq!(result.kind, "local");
    }

    #[test]
    fn first_remote_site_wins_when_networks_overlap() {
        let config = demo_config();
        let result = preview(&config, IpAddr::from_str("192.168.0.1").unwrap());
        assert_eq!(result.kind, "site");
        assert_eq!(result.site_id.as_deref(), Some("home-b"));
    }

    #[test]
    fn site_order_changes_overlap_destination() {
        let config =
            apply_site_order(&demo_config(), &["home-c".to_owned(), "home-b".to_owned()]).unwrap();
        let result = preview(&config, IpAddr::from_str("192.168.0.1").unwrap());
        assert_eq!(result.site_id.as_deref(), Some("home-c"));
    }

    #[test]
    fn disabled_site_is_skipped() {
        let mut config = demo_config();
        config.sites[0].enabled = false;
        let result = preview(&config, IpAddr::from_str("192.168.0.1").unwrap());
        assert_eq!(result.site_id.as_deref(), Some("home-c"));
    }

    #[test]
    fn unmatched_destination_stays_direct() {
        let result = preview(&demo_config(), IpAddr::from_str("203.0.113.7").unwrap());
        assert_eq!(result.kind, "direct");
    }

    #[test]
    fn invalid_site_order_is_rejected() {
        let error = apply_site_order(&demo_config(), &["home-b".to_owned(), "home-b".to_owned()])
            .unwrap_err();
        assert!(error.contains("重复"));
    }

    #[test]
    fn added_site_is_normalized_enabled_and_lower_priority() {
        let config = apply_add_site(
            &demo_config(),
            "  房子 D  ",
            &[
                "192.168.0.42/24".to_owned(),
                "192.168.0.0/24".to_owned(),
                "fd42:1234::/48".to_owned(),
            ],
        )
        .unwrap();

        let added = config.sites.last().unwrap();
        assert_eq!(added.name, "房子 D");
        assert_eq!(added.networks, vec!["192.168.0.0/24", "fd42:1234::/48"]);
        assert!(added.enabled);
        assert!(!added.is_demo);
        assert_eq!(
            preview(&config, IpAddr::from_str("192.168.0.1").unwrap())
                .site_id
                .as_deref(),
            Some("home-b")
        );
    }

    #[test]
    fn adding_site_rejects_missing_name_or_invalid_network() {
        let config = demo_config();
        assert!(apply_add_site(&config, "  ", &["10.0.0.0/8".to_owned()]).is_err());
        assert!(apply_add_site(&config, "House D", &["10.0.0.1/99".to_owned()]).is_err());
    }

    #[test]
    fn older_site_configs_keep_the_demo_label() {
        let json = r#"{
            "version": 1,
            "localNetworks": [],
            "sites": [{
                "id": "home-b",
                "name": "房子 B",
                "description": "家庭网络",
                "networks": ["192.168.0.0/24"],
                "enabled": true,
                "tint": "blue"
            }]
        }"#;
        let config: AppConfig = serde_json::from_str(json).unwrap();
        assert!(config.sites[0].is_demo);
    }

    #[test]
    fn invalid_config_network_is_rejected() {
        let mut config = demo_config();
        config.sites[0].networks = vec!["192.168.0.0/99".to_owned()];
        assert!(config.validate().is_err());
    }

    #[test]
    fn site_settings_survive_config_store_reload() {
        let unique = format!(
            "linkx-config-test-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        );
        let directory = std::env::temp_dir().join(unique);
        let path = directory.join("config.json");

        let store = ConfigStore::load(path.clone()).unwrap();
        let reordered = apply_site_order(
            &store.lock().unwrap(),
            &["home-c".to_owned(), "home-b".to_owned()],
        )
        .unwrap();
        store
            .update(|c| {
                *c = reordered;
                Ok(())
            })
            .unwrap();

        store
            .update(|c| {
                c.sites[0].enabled = false;
                c.sites[0].networks = normalize_networks(&["192.168.1.109".to_owned()])?;
                Ok(())
            })
            .unwrap();
        assert!(
            store
                .update(|c| {
                    c.sites[0].networks = vec!["invalid".to_owned()];
                    Ok(())
                })
                .is_err()
        );
        drop(store);

        let reloaded = ConfigStore::load(path).unwrap();
        let config = reloaded.lock().unwrap();
        assert_eq!(config.sites[0].id, "home-c");
        assert!(!config.sites[0].enabled);
        assert_eq!(config.sites[0].networks, ["192.168.1.109/32"]);
        assert_eq!(config.sites[1].id, "home-b");

        drop(config);
        drop(reloaded);
        fs::remove_dir_all(directory).unwrap();
    }
}
