import { subnetPreview, type Kind } from "./scope";
import { defaults, websiteHost, type WebsiteOptions } from "./Website";
export type Protocol = "" | "udp" | "both";
export type ShareDraft = {
  ip: string;
  port: number;
  ports: number[];
  domain: string;
  kind: Kind;
  protocol: Protocol;
  ping: boolean;
  website?: WebsiteOptions;
};
export type ShareEdit = {
  protocol?: Protocol;
  ping?: boolean;
  website?: WebsiteOptions;
  pin?: string;
};
export function formatTarget(s: {
  ip: string;
  domain?: string;
  port: number;
  ports?: number[];
  website?: WebsiteOptions;
}) {
  const host = s.domain || (s.ip.includes(":") ? "[" + s.ip + "]" : s.ip);
  return s.website || !s.port
    ? host
    : host + ":" + (s.ports?.length ? s.ports : [s.port]).join(",");
}
export const protoText = (p?: string) =>
  p === "udp"
    ? "UDP"
    : p === "both"
      ? "TCP + UDP"
      : p === "ping"
        ? "Ping"
        : "TCP";
export function parseTarget(
  value: string,
  options: ShareEdit = {},
): ShareDraft {
  const raw = value.trim();
  const base: ShareDraft = {
    ip: "",
    port: 0,
    ports: [],
    domain: "",
    protocol: "",
    ping: false,
    kind: "service",
  };
  const range = subnetPreview(raw);
  if (range)
    return {
      ...base,
      ip: range.cidr,
      kind: "subnet",
      protocol: options.protocol ?? "both",
      ping: !!options.ping,
    };
  if (!raw || /[\s\\@]/.test(raw))
    throw Error("请输入地址，请勿包含账号或密码");
  const url = /^https?:\/\//i.test(raw);
  const input = raw.replace(/^https?:\/\//i, "");
  if (!url && /[/?#]/.test(input))
    throw Error(
      "网段请用 192.168.1.* 或 192.168.1.0/24，网址请带 http 或 https",
    );
  const authority = input.split(/[/?#]/)[0];
  const match = /^(\[[0-9a-f:]+\]|[^:]+)(?::([\d,，]+))?$/i.exec(authority);
  if (!match) throw Error("请检查地址和端口，IPv6 使用 [地址]:端口");
  let host = match[1].toLowerCase().replace(/\.$/, "");
  let ports = match[2]?.split(/[,，]/).map(Number) ?? [];
  if (
    ports.length > 48 ||
    ports.some((p) => !Number.isInteger(p) || p < 1 || p > 65535) ||
    new Set(ports).size !== ports.length ||
    (url && ports.length > 1)
  )
    throw Error("端口须为 1–65535 且不能重复");
  const ipv4 = /^[.\d]+$/.test(host);
  if (
    ipv4 &&
    (host.split(".").length !== 4 ||
      host
        .split(".")
        .some((x) => !/^(0|[1-9]\d{0,2})$/.test(x) || Number(x) > 255))
  )
    throw Error("请检查 IPv4 地址");
  const ipv6 = host.startsWith("[");
  if (ipv6) {
    try {
      host = new URL("http://" + host).hostname.slice(1, -1);
    } catch {
      throw Error("请检查 IPv6 地址");
    }
  }
  const loop = host === "localhost" || host === "127.0.0.1" || host === "::1";
  const local =
    ipv4 && /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(host);
  const numeric = ipv4 || ipv6 || loop;
  const wildcard = host.startsWith("*.");
  if (!numeric) {
    const canonical = websiteHost(wildcard ? host.slice(2) : host);
    if (!canonical || /^[.\d]+$/.test(canonical))
      throw Error("请输入完整域名、IP 或私有网段");
    host = (wildcard ? "*." : "") + canonical;
  }
  const isSite = !numeric && !wildcard && !ports.length && !options.pin;
  if (isSite) {
    const website =
      options.website ??
      (url
        ? {
            ...defaults,
            https: /^https:/i.test(raw),
            http: /^http:/i.test(raw),
            subdomains: false,
          }
        : { ...defaults });
    return { ...base, kind: "website", domain: host, website };
  }
  if (!ports.length && (url || !numeric))
    ports = [/^http:/i.test(raw) ? 80 : 443];
  if (!ports.length) {
    if (!local)
      throw Error("公网、IPv6 和本机地址需指定端口，例如 localhost:3000");
    return {
      ...base,
      kind: "host",
      ip: host,
      protocol: options.protocol ?? "both",
      ping: !!options.ping,
    };
  }
  const ip = options.pin ?? (numeric ? host : "");
  return {
    ...base,
    kind: !ip ? "domain" : local && !options.pin ? "service" : "endpoint",
    ip,
    domain: numeric ? "" : host,
    port: ports[0],
    ports: ports.length > 1 ? ports : [],
    protocol: loop ? "" : (options.protocol ?? ""),
  };
}
export function preview(s: ShareDraft) {
  if (s.website) {
    const w = s.website;
    return [
      s.domain + (w.subdomains ? " 及子域名" : ""),
      [w.http && "80", w.https && "443"].filter(Boolean).join("、") ||
        "请选择端口",
      "TCP · 全部路径",
      w.system ? "跟随系统代理" : "直连",
    ].join(" · ");
  }
  const subnet = subnetPreview(s.ip);
  const label = subnet ? subnet.first + " – " + subnet.last : formatTarget(s);
  return [
    label,
    s.domain && s.ip ? "固定到 " + s.ip : "",
    s.port ? protoText(s.protocol) : "全部 " + protoText(s.protocol) + " 端口",
    s.ping ? "允许 Ping" : "",
    s.domain.startsWith("*.") ? "不含根域名" : "",
  ]
    .filter(Boolean)
    .join(" · ");
}
