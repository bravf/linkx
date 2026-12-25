import { useEffect, useRef, useState } from "react";
import { invoke } from "@tauri-apps/api/core";

export type WebsiteOptions = {
  subdomains: boolean;
  https: boolean;
  http: boolean;
  system: boolean;
};

export const defaults: WebsiteOptions = {
  subdomains: true, https: true, http: true, system: true,
};

export function websiteHost(text: string): string {
  const raw = text.trim();
  if (!raw || /[\\\s*]/.test(raw)) return "";
  try {
    const u = new URL(/^https?:\/\//i.test(raw) ? raw : "https://" + raw);
    const host = u.hostname.toLowerCase().replace(/\.$/, "");
    if (u.username || u.password || u.port || !host.includes(".") ||
        /^[\d.]+$/.test(host) || host.includes(":") || host.length > 253 ||
        !host.split(".").every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) return "";
    return host;
  } catch {
    return "";
  }
}

export function siteDescription(host: string, opts: WebsiteOptions) {
  const ports = [opts.https && "HTTPS 443", opts.http && "HTTP 80"].filter(Boolean);
  return [host + (opts.subdomains ? " 及其子域名" : ""), ...ports,
          opts.system ? "跟随系统代理" : "直接连接"].join(" · ");
}

type Probe = {
  error?: string;
  results?: { port: number; route?: string; status?: number; error?: string }[];
};

export function WebsiteCheck({host, options, auto = false}: {
  host: string; options: WebsiteOptions; auto?: boolean;
}) {
  const [probe, setProbe] = useState<Probe>();
  const [pending, setPending] = useState(false);
  const seq = useRef(0);
  async function check() {
    const request = ++seq.current;
    setPending(true);
    setProbe(undefined);
    try {
      const result = await invoke<Probe>("direct", {
        request: {action: "probewebsite", domain: host, website: options},
      });
      if (seq.current === request) setProbe(result);
    } catch {
      if (seq.current === request) setProbe({error:"检测未完成，请重试"});
    } finally {
      if (seq.current === request) setPending(false);
    }
  }
  // Callers key this component by normalized hostname and options. A stale
  // response must never describe an edited domain or its new route.
  useEffect(() => {
    const start = seq.current;
    const timer = auto ? window.setTimeout(() => { if (start === seq.current) void check(); }, 450) : undefined;
    return () => { ++seq.current; window.clearTimeout(timer); };
  }, [auto]);
  return (
    <div className="siteCheck" aria-live="polite">
      <div className="row">
        <small className="grow">仅检测本机到 {host} 的连接，不跟随跳转</small>
        <button type="button" className="text" disabled={pending} onClick={check}>
          {pending ? "检测中…" : probe ? "重新检测" : "检测连接"}
        </button>
      </div>
      {probe?.error && <small role="alert">{probe.error}</small>}
      {probe?.results?.map((r) => (
        <small key={r.port} className={r.error || (r.status ?? 0) >= 400 ? "siteFail" : "siteResult"}>
          {r.port === 443 ? "HTTPS" : "HTTP"} · {r.route && r.route + " · "}
          {r.error || (r.status && r.status >= 400 ? "网站返回 " : r.status && r.status >= 300 ? "跳转 " : "响应 ") + r.status}
        </small>
      ))}
    </div>
  );
}

export function WebsiteFields({value, options, change}: {
  value: string; options: WebsiteOptions;
  change: (value: string, options: WebsiteOptions) => void;
}) {
  const host = websiteHost(value);
  const [committed, setCommitted] = useState(host);
  const choices = [
    ["https","HTTPS (443)"], ["http","HTTP (80)"],
    ["subdomains","包含子域名"], ["system","跟随系统代理"],
  ] as const;
  return <>
    <label>网站地址
      <input required aria-label="网站地址" value={value} maxLength={2048}
        autoCapitalize="none" autoComplete="off" spellCheck={false}
        placeholder="example.com 或粘贴完整网址"
        onChange={e => { setCommitted(""); change(e.target.value, options); }}
        onBlur={() => setCommitted(host)} />
    </label>
    <div className="siteOptions">
      {choices.map(([key, label]) => (
        <label key={key} className="choice">
          <input type="checkbox" checked={options[key]}
            onChange={e => change(value, {...options, [key]:e.target.checked})} />
          {label}
        </label>
      ))}
    </div>
    {value.trim() && !host ? <small role="alert">请输入完整网站域名。自定义端口请用动态域名，网址中不能包含账号或密码。</small>
      : !options.http && !options.https ? <small role="alert">请至少选择一个端口。</small>
      : <>
        <div className="siteScope">
          {host && <strong>{host}{options.subdomains ? " 和 *." + host : ""}</strong>}
          共享所选 TCP 端口的全部路径。{options.system ? "系统代理可自行解析域名，请只使用可信代理。" : "直接使用本机路由，不使用系统代理。"}
        </div>
        {host && <WebsiteCheck key={host+JSON.stringify(options)} host={host} options={options} auto={committed === host}/>}
      </>}
  </>;
}
