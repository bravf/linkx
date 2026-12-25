use std::{net::IpAddr, time::SystemTime};

use crate::{AccessPolicy, AccessRequest, RouteDecision, RouteTable, TransportProtocol};

/// The result of combining route selection with the caller's access policy.
///
/// `Denied` retains the selected site so a client can report the correct
/// target and must not silently try a lower-priority overlapping site.
#[derive(Clone, Debug, Eq, PartialEq)]
pub enum ConnectionPlan {
    Local,
    Direct,
    Denied { site_id: String },
    Remote { site_id: String },
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub struct ConnectionRequest<'a> {
    pub caller_id: &'a str,
    pub destination: IpAddr,
    pub port: u16,
    pub protocol: TransportProtocol,
    pub now: SystemTime,
}

/// Plans a connection using route priority first, then authorization.
///
/// The selected remote site is fixed before authorization is checked. A
/// denial therefore cannot cause an accidental fallback to another site.
pub fn plan_connection(
    routes: &RouteTable,
    policy: &AccessPolicy,
    request: ConnectionRequest<'_>,
) -> ConnectionPlan {
    match routes.decide(request.destination) {
        RouteDecision::Local => ConnectionPlan::Local,
        RouteDecision::Direct => ConnectionPlan::Direct,
        RouteDecision::Site { site_id } => {
            let allowed = policy.allows(AccessRequest {
                caller_id: request.caller_id,
                site_id: &site_id,
                destination: request.destination,
                port: request.port,
                protocol: request.protocol,
                now: request.now,
            });

            if allowed {
                ConnectionPlan::Remote { site_id }
            } else {
                ConnectionPlan::Denied { site_id }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{AccessRule, Site};
    use ipnet::IpNet;
    use std::{net::Ipv4Addr, str::FromStr, time::Duration};

    fn site(id: &str) -> Site {
        Site {
            id: id.to_owned(),
            name: id.to_owned(),
            enabled: true,
            networks: vec![IpNet::from_str("192.168.0.0/24").unwrap()],
        }
    }

    fn allow_rule(site_id: &str) -> AccessRule {
        AccessRule {
            caller_id: "mac-a".to_owned(),
            site_id: site_id.to_owned(),
            destination: IpAddr::V4(Ipv4Addr::new(192, 168, 0, 10)),
            tcp_ports: [443].into_iter().collect(),
            valid_until: None,
            revoked: false,
        }
    }

    fn request() -> ConnectionRequest<'static> {
        ConnectionRequest {
            caller_id: "mac-a",
            destination: "192.168.0.10".parse().unwrap(),
            port: 443,
            protocol: TransportProtocol::Tcp,
            now: SystemTime::UNIX_EPOCH + Duration::from_secs(1),
        }
    }

    #[test]
    fn denied_host_port_never_falls_back_to_an_allowed_subnet() {
        let mut exact = site("home-c");
        exact.networks = vec![IpNet::from(request().destination)];
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![site("home-b"), exact],
        };
        let mut restricted = allow_rule("home-c");
        restricted.tcp_ports = [22].into_iter().collect();
        let policy = AccessPolicy {
            rules: vec![allow_rule("home-b"), restricted],
        };
        assert_eq!(
            plan_connection(&routes, &policy, request()),
            ConnectionPlan::Denied {
                site_id: "home-c".into()
            }
        );
        assert_eq!(
            plan_connection(
                &routes,
                &policy,
                ConnectionRequest {
                    port: 22,
                    ..request()
                }
            ),
            ConnectionPlan::Remote {
                site_id: "home-c".into()
            }
        );
    }

    #[test]
    fn selected_site_is_denied_without_falling_back_to_an_authorized_site() {
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![site("home-b"), site("home-c")],
        };
        let policy = AccessPolicy {
            rules: vec![allow_rule("home-c")],
        };

        assert_eq!(
            plan_connection(&routes, &policy, request()),
            ConnectionPlan::Denied {
                site_id: "home-b".to_owned()
            }
        );
    }

    #[test]
    fn local_and_unmanaged_destinations_are_not_subject_to_remote_policy() {
        let policy = AccessPolicy::default();
        let local_routes = RouteTable {
            local_networks: vec![IpNet::from_str("192.168.0.0/24").unwrap()],
            sites: vec![site("home-b")],
        };
        assert_eq!(
            plan_connection(&local_routes, &policy, request()),
            ConnectionPlan::Local
        );

        let direct_routes = RouteTable::default();
        assert_eq!(
            plan_connection(&direct_routes, &policy, request()),
            ConnectionPlan::Direct
        );
    }

    #[test]
    fn allowed_remote_request_keeps_its_selected_site() {
        let routes = RouteTable {
            local_networks: vec![],
            sites: vec![site("home-b"), site("home-c")],
        };
        let policy = AccessPolicy {
            rules: vec![allow_rule("home-b"), allow_rule("home-c")],
        };

        assert_eq!(
            plan_connection(&routes, &policy, request()),
            ConnectionPlan::Remote {
                site_id: "home-b".to_owned()
            }
        );
    }
}
