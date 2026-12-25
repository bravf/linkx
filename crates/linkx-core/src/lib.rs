//! Platform-independent policy primitives used by LinkX clients and gateways.

mod access;
mod connection;
mod route;

pub use access::{AccessPolicy, AccessRequest, AccessRule, TransportProtocol};
pub use connection::{ConnectionPlan, ConnectionRequest, plan_connection};
pub use route::{RouteDecision, RouteMatch, RouteTable, Site};
