use std::net::IpAddr;

use ipnet::IpNet;

/// A remote site's advertised destinations. Site order breaks ties within a tier.
///
/// Connection health is intentionally absent from this type. A selected site
/// stays selected when it is offline, so a failure cannot silently route a
/// connection to another site.
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Site {
    pub id: String,
    pub name: String,
    pub enabled: bool,
    pub networks: Vec<IpNet>,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub enum RouteDecision {
    Local,
    Site { site_id: String },
    Direct,
}

/// The winning rule, for diagnostics without rerunning the routing policy.
#[derive(Clone, Debug, Eq, PartialEq)]
pub enum RouteMatch<'a> {
    Local(IpNet),
    Site { site: &'a Site, network: IpNet },
    Direct,
}

/// Ordered policy for new connections. Each active flow retains its decision.
#[derive(Clone, Debug, Default, Eq, PartialEq)]
pub struct RouteTable {
    pub local_networks: Vec<IpNet>,
    pub sites: Vec<Site>,
}

impl RouteTable {
    pub fn decide(&self, destination: IpAddr) -> RouteDecision {
        match self.resolve(destination) {
            RouteMatch::Local(_) => RouteDecision::Local,
            RouteMatch::Site { site, .. } => RouteDecision::Site {
                site_id: site.id.clone(),
            },
            RouteMatch::Direct => RouteDecision::Direct,
        }
    }

    pub fn resolve(&self, destination: IpAddr) -> RouteMatch<'_> {
        if let Some(&network) = self
            .local_networks
            .iter()
            .find(|network| network.contains(&destination))
        {
            return RouteMatch::Local(network);
        }

        // The first covering subnet is provisional until all higher-priority
        // host rules have been considered. Subnet prefix length is not a tie-breaker.
        let host = IpNet::from(destination);
        let mut first_subnet = None;
        for site in self.sites.iter().filter(|site| site.enabled) {
            for &network in &site.networks {
                if network == host {
                    return RouteMatch::Site { site, network };
                }
                if first_subnet.is_none() && network.contains(&destination) {
                    first_subnet = Some(RouteMatch::Site { site, network });
                }
            }
        }
        first_subnet.unwrap_or(RouteMatch::Direct)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::str::FromStr;

    fn net(value: &str) -> IpNet {
        IpNet::from_str(value).expect("valid network")
    }

    fn site(id: &str, networks: &[&str]) -> Site {
        Site {
            id: id.to_owned(),
            name: id.to_owned(),
            enabled: true,
            networks: networks.iter().map(|value| net(value)).collect(),
        }
    }

    #[test]
    fn local_network_wins_over_any_remote_site() {
        let routes = RouteTable {
            local_networks: vec![net("192.168.0.0/24")],
            sites: vec![site("home-b", &["192.168.0.1/32"])],
        };

        assert_eq!(
            routes.decide("192.168.0.1".parse().unwrap()),
            RouteDecision::Local
        );
    }

    #[test]
    fn explicit_host_beats_an_earlier_subnet_for_both_families() {
        for (addr, subnet, exact) in [
            ("192.168.1.109", "192.168.1.0/24", "192.168.1.109/32"),
            ("fd42::109", "fd42::/64", "fd42::109/128"),
        ] {
            let mut routes = RouteTable {
                local_networks: vec![],
                sites: vec![
                    site("b", &[subnet]),
                    site("c", &[subnet, exact]),
                    site("d", &[exact]),
                ],
            };
            let addr = addr.parse().unwrap();
            assert_eq!(
                routes.resolve(addr),
                RouteMatch::Site {
                    site: &routes.sites[1],
                    network: net(exact)
                }
            );
            routes.sites.swap(1, 2);
            assert_eq!(
                routes.decide(addr),
                RouteDecision::Site {
                    site_id: "d".into()
                }
            );
            routes.sites[1].enabled = false;
            routes.sites[2].enabled = false;
            assert_eq!(
                routes.decide(addr),
                RouteDecision::Site {
                    site_id: "b".into()
                }
            );
        }
    }

    #[test]
    fn subnet_ties_follow_site_order_even_when_prefix_lengths_differ() {
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![
                site("b", &["192.168.0.0/16"]),
                site("c", &["192.168.1.0/24"]),
            ],
        };
        assert_eq!(
            routes.decide("192.168.1.109".parse().unwrap()),
            RouteDecision::Site {
                site_id: "b".into()
            }
        );
    }

    #[test]
    fn first_enabled_remote_site_wins_for_new_connections() {
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![
                site("home-c", &["10.0.0.0/8", "192.168.0.0/24"]),
                site("home-b", &["192.168.0.0/24"]),
            ],
        };

        assert_eq!(
            routes.decide("192.168.0.1".parse().unwrap()),
            RouteDecision::Site {
                site_id: "home-c".to_owned()
            }
        );
    }

    #[test]
    fn disabled_site_is_skipped_and_unmatched_ip_is_direct() {
        let mut disabled = site("home-b", &["192.168.0.0/24"]);
        disabled.enabled = false;
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![disabled],
        };

        assert_eq!(
            routes.decide("192.168.0.1".parse().unwrap()),
            RouteDecision::Direct
        );
    }

    #[test]
    fn supports_ipv6_networks() {
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![site("home-v6", &["fd42:1234::/48"])],
        };

        assert_eq!(
            routes.decide("fd42:1234::5".parse().unwrap()),
            RouteDecision::Site {
                site_id: "home-v6".to_owned()
            }
        );
    }
}
