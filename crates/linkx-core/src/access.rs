use std::{collections::BTreeSet, net::IpAddr, time::SystemTime};

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum TransportProtocol {
    Tcp,
    Udp,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub struct AccessRule {
    pub caller_id: String,
    pub site_id: String,
    pub destination: IpAddr,
    pub tcp_ports: BTreeSet<u16>,
    pub valid_until: Option<SystemTime>,
    pub revoked: bool,
}

#[derive(Clone, Debug, Default, Eq, PartialEq)]
pub struct AccessPolicy {
    pub rules: Vec<AccessRule>,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub struct AccessRequest<'a> {
    pub caller_id: &'a str,
    pub site_id: &'a str,
    pub destination: IpAddr,
    pub port: u16,
    pub protocol: TransportProtocol,
    pub now: SystemTime,
}

impl AccessPolicy {
    pub fn allows(&self, request: AccessRequest<'_>) -> bool {
        if request.port == 0 || request.protocol != TransportProtocol::Tcp {
            return false;
        }

        self.rules.iter().any(|rule| {
            !rule.revoked
                && rule.caller_id == request.caller_id
                && rule.site_id == request.site_id
                && rule.destination == request.destination
                && rule.tcp_ports.contains(&request.port)
                && rule
                    .valid_until
                    .is_none_or(|valid_until| request.now < valid_until)
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{net::Ipv4Addr, time::Duration};

    fn request<'a>(now: SystemTime) -> AccessRequest<'a> {
        AccessRequest {
            caller_id: "laptop-a",
            site_id: "home-b",
            destination: IpAddr::V4(Ipv4Addr::new(192, 168, 1, 20)),
            port: 443,
            protocol: TransportProtocol::Tcp,
            now,
        }
    }

    fn rule(valid_until: Option<SystemTime>) -> AccessRule {
        AccessRule {
            caller_id: "laptop-a".into(),
            site_id: "home-b".into(),
            destination: IpAddr::V4(Ipv4Addr::new(192, 168, 1, 20)),
            tcp_ports: [443].into_iter().collect(),
            valid_until,
            revoked: false,
        }
    }

    #[test]
    fn only_authorized_caller_site_host_and_port_are_allowed() {
        let now = SystemTime::UNIX_EPOCH + Duration::from_secs(100);
        let policy = AccessPolicy {
            rules: vec![rule(None)],
        };

        assert!(policy.allows(request(now)));

        let mut other_caller = request(now);
        other_caller.caller_id = "another-device";
        assert!(!policy.allows(other_caller));

        let mut other_site = request(now);
        other_site.site_id = "home-c";
        assert!(!policy.allows(other_site));

        let mut other_host = request(now);
        other_host.destination = "192.168.1.21".parse().unwrap();
        assert!(!policy.allows(other_host));

        let mut other_port = request(now);
        other_port.port = 22;
        assert!(!policy.allows(other_port));
    }

    #[test]
    fn revoked_expired_udp_and_zero_port_requests_are_denied() {
        let now = SystemTime::UNIX_EPOCH + Duration::from_secs(100);
        let mut revoked_rule = rule(None);
        revoked_rule.revoked = true;
        assert!(
            !AccessPolicy {
                rules: vec![revoked_rule]
            }
            .allows(request(now))
        );

        let expired = AccessPolicy {
            rules: vec![rule(Some(now))],
        };
        assert!(!expired.allows(request(now)));

        let policy = AccessPolicy {
            rules: vec![rule(None)],
        };
        let mut udp = request(now);
        udp.protocol = TransportProtocol::Udp;
        assert!(!policy.allows(udp));

        let mut zero_port = request(now);
        zero_port.port = 0;
        assert!(!policy.allows(zero_port));
    }
}
