export const kinds = {
  service: "指定服务",
  host: "单个 IP",
  subnet: "网段",
  endpoint: "独立服务",
  domain: "动态域名",
  website: "网站",
} as const;
export type Kind = keyof typeof kinds;
export function kindOf(
  s?: {
    ip: string;
    port: number;
    endpoint?: boolean;
    dynamic?: boolean;
    website?: object;
  } | null,
): Kind {
  if (s?.website) return "website";
  if (s?.dynamic) return "domain";
  return s?.endpoint
    ? "endpoint"
    : !s || s.port
      ? "service"
      : s.ip.includes("/")
        ? "subnet"
        : "host";
}
const formatIP = (ip: number) =>
  [24, 16, 8, 0].map((n) => (ip >>> n) & 255).join(".");
export function subnetPreview(value: string) {
  const text = value.trim();
  const parts = text.split("/");
  if (parts.length > 2) return;
  const bytes = parts[0].split(".");
  if (bytes.length !== 4) return;
  const star = bytes.indexOf("*");
  if (
    star >= 0 &&
    (parts.length !== 1 || bytes.slice(star).some((b) => b !== "*"))
  )
    return;
  if (star < 0 && !/^(0|[1-9]\d?)$/.test(parts[1] ?? "")) return;
  const bits = star >= 0 ? star * 8 : Number(parts[1]);
  if (bits < 8 || bits >= 32) return;
  const nums = bytes.map((b) =>
    b === "*" ? 0 : /^(0|[1-9]\d{0,2})$/.test(b) ? Number(b) : NaN,
  );
  if (nums.some((n) => !Number.isInteger(n) || n > 255)) return;
  const [a, b] = nums;
  if (
    !(
      a === 10 ||
      (a === 172 && b >= 16 && b < 32 && bits >= 12) ||
      (a === 192 && b === 168 && bits >= 16)
    )
  )
    return;
  const start = nums.reduce((n, b) => n * 256 + b, 0);
  const size = 2 ** (32 - bits);
  if (start % size !== 0) return;
  return {
    cidr: formatIP(start) + "/" + bits,
    first: formatIP(start),
    last: formatIP(start + size - 1),
    size,
  };
}
