import { formatTarget, protoText, type Protocol } from "./sharing";
import type { WebsiteOptions } from "./Website";

export type Service = {
  protocol?: Protocol | "ping";
  ports?: number[];
  ping?: boolean;
  website?: WebsiteOptions;
  dynamic?: boolean;
  endpoint?: boolean;
  domain?: string;
  id: string;
  name: string;
  ip: string;
  port: number;
};

export type Remote = Service & {
  group?: string;
  site?: boolean;
  source?: string;
  entry?: number;
  original?: "starting" | "ready" | "failed" | "conflict";
  issue?: string;
  issueKind?: "starting" | "shadowed" | "paused";
  originalIP?: string;
  health?: "checking" | "reachable" | "unreachable" | "interrupted";
  checked?: number;
  route:
    | "endpoint"
    | "failed"
    | "local"
    | "ready"
    | "starting"
    | "off"
    | "shadowed"
    | "paused";
};
type Access = {
  phase: "off" | "starting" | "ready";
  enabled?: boolean;
  note: string;
};
export const statusText = {
  ready: "已接入",
  partial: "部分接入",
  starting: "接入中",
  failed: "接入失败",
  local: "本机优先",
  shadowed: "其他设备优先",
  conflict: "地址冲突",
  paused: "已暂停",
  off: "远程访问已关闭",
};
export type Status = keyof typeof statusText;
export const wildcard = (s: Remote) =>
  !!s.dynamic && !!s.domain?.startsWith("*.");
export const endpointAddress = (s: Remote) =>
  s.entry ? "127.0.0.1:" + s.entry : formatTarget(s);
export function accessStatus(s: Remote, access: Access): Status {
  if (s.route === "paused") return "paused";
  if (!(access.enabled ?? access.phase !== "off")) return "off";
  if (access.phase !== "ready")
    return access.phase === "off" && access.note ? "failed" : "starting";
  if (s.entry) return "ready";
  if (s.issueKind) return s.issueKind;
  if (s.original === "conflict") return s.source ? "shadowed" : "conflict";
  if (s.original) return s.original;
  if (s.issue) return "failed";
  return s.route === "endpoint" || s.route === "off" ? "starting" : s.route;
}
function combined(states: Status[]): Status {
  if (states.every((state) => state === states[0])) return states[0];
  if (states.includes("ready")) return "partial";
  if (states.includes("failed")) return "failed";
  if (states.includes("starting")) return "starting";
  return "conflict";
}

export type ReceivedItem = { service: Remote; status: Status };
export type ReceivedGroup = {
  key: string;
  items: ReceivedItem[];
  status: Status;
  target: string;
  hint: string;
};
function summary(items: ReceivedItem[]) {
  const services = items.map((item) => item.service);
  const s = services[0];
  if (s.site) {
    const root = services.find((item) => !wildcard(item));
    if (root && !services.some((item) => item.entry))
      return {
        target: root.domain!,
        hint: services.some(wildcard) ? "包含子域名" : "",
      };
  }
  if (services.length === 1)
    return {
      target: endpointAddress(s),
      hint: s.entry
        ? "独立入口"
        : s.port
          ? s.protocol
            ? protoText(s.protocol)
            : ""
          : s.protocol === "ping"
            ? "Ping"
            : "全部 " + protoText(s.protocol) + " 端口",
    };
  const ports = [...new Set(services.map((item) => item.port).filter(Boolean))];
  const protocols = [
    ...new Set(services.map((item) => protoText(item.protocol))),
  ].join(" + ");
  return {
    target:
      ports.length === 1 && !services.some((item) => item.entry)
        ? formatTarget(s)
        : s.domain || s.ip,
    hint: [
      ports.length > 1
        ? ports.length + " 个端口"
        : ports.length
          ? ""
          : "全部端口",
      protocols,
    ]
      .filter(Boolean)
      .join(" · "),
  };
}
// Group a single peer's advertised rules only. A legacy grant has no parent ID.
// Keep unrelated targets separate even if a peer reuses a group identifier.
export function receivedGroups(
  services: Remote[],
  access: Access,
): ReceivedGroup[] {
  const buckets = new Map<string, ReceivedItem[]>();
  for (const s of services) {
    const host = s.site ? s.domain?.replace(/^\*\./, "") : s.domain;
    const key = JSON.stringify([
      s.group ? "rule" : "grant",
      s.group || s.id,
      s.name,
      s.ip,
      host,
      !!s.site,
      !!s.dynamic,
      !!s.endpoint,
      !!s.port,
    ]);
    const item = { service: s, status: accessStatus(s, access) };
    const bucket = buckets.get(key);
    if (bucket) bucket.push(item);
    else buckets.set(key, [item]);
  }
  return Array.from(buckets, ([key, items]) => {
    if (items[0].service.site)
      items.sort(
        ({ service: a }, { service: b }) =>
          Number(wildcard(a)) - Number(wildcard(b)) || b.port - a.port,
      );
    return {
      key,
      items,
      status: combined(items.map((item) => item.status)),
      ...summary(items),
    };
  });
}
