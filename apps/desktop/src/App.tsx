import { useState, useEffect, useRef, type ReactNode } from "react";
import { invoke } from "@tauri-apps/api/core";
import {
  Monitor,
  Network,
  History,
  Settings,
  Plus,
  Copy,
  Check,
  ArrowRight,
  Link2,
  Cloud,
  Split,
  X,
  Pencil,
  Trash2,
  GripVertical,
  Globe,
  ArrowUp,
  ArrowDown,
  Server,
  ArrowUpRight,
  ArrowDownLeft,
  LockKeyhole,
  Clock3,
  ArrowLeft,
  SlidersHorizontal,
  Search,
  ChevronDown,
  ExternalLink,
  Cable,
  Laptop,
  CircleAlert,
  FolderOpen,
} from "lucide-react";
import { version } from "../package.json";
import { kinds, kindOf, type Kind } from "./scope";
import {
  formatTarget,
  parseTarget,
  preview,
  protoText,
  type Protocol,
  type ShareEdit,
  type ShareDraft,
} from "./sharing";
import { WebsiteCheck, siteDescription, type WebsiteOptions } from "./Website";
import { PathDiagnostics, type PathReport } from "./PathDiagnostics";
import {
  receivedGroups,
  statusText,
  wildcard as isWildcard,
  endpointAddress,
  type ReceivedGroup,
  type ReceivedItem,
  type Service,
  type Remote,
  type Status,
} from "./received";
import { Select } from "./Select";
import "./App.css";
import "./Dialogs.css";

type Device = {
  number?: string;
  id: string;
  name: string;
  paused: boolean;
  noAccess: boolean;
};
type Rule = Service & {
  protocol?: Protocol;
  peers: string[];
  enabled: boolean;
  available: boolean;
};
type Peer = Device & {
  localReport?: PathReport;
  remoteReport?: PathReport;
  version?: string;
  control?: string;
  pathFailure?: string;
  transport?: "relay" | "direct" | "idle" | "joining" | "unknown" | "mixed";
  sharing?: { recent: boolean; open: number; upload: number };
  status: "online" | "connecting" | "offline" | "paused";
  note: string;
  latency: number;
  services: Remote[];
  sent: number;
  received: number;
  uploadRate?: number;
  downloadRate?: number;
  saved?: number;
  assets?: boolean;
};
type DeviceRequest = {
  id: string;
  number: string;
  name: string;
  message: string;
  outgoing: boolean;
  invalid?: boolean;
  created: number;
};
type State = {
  stamp: string;
  localRank?: number;
  access: {
    component?: "missing" | "ready" | "stopped" | "update" | "working";
    manage?: boolean;
    componentError?: string;
    enabled?: boolean;
    phase: "off" | "starting" | "ready";
    note: string;
    count: number;
  };
  self: Device;
  peers: Peer[];
  rules: Rule[];
  requests?: DeviceRequest[] | null;
  blocked?: string[] | null;
  directoryError?: string;
  logs: { at: number; device: string; event: string }[];
  revision: number;
  error?: string;
};
type Action = {
  items?: ShareDraft[];
  stamp?: string;
  selection?: string[];
  website?: WebsiteOptions;
  kind?: Kind;
  domain?: string;
  draft?: boolean;
  action: string;
  id?: string;
  peer?: string;
  message?: string;
  enabled?: boolean;
  name?: string;
  peers?: string[];
  ip?: string;
  port?: number;
};
type Call = (req: Action) => Promise<State | undefined>;
const pages = ["我的设备", "我的共享", "访问记录", "设置"];
const icons = [Monitor, Network, History, Settings];
function Switch({
  checked,
  onChange,
  "aria-label": label,
}: {
  checked: boolean;
  onChange: (on: boolean) => void;
  "aria-label": string;
}) {
  return (
    <button
      type="button"
      role="switch"
      className="switch"
      aria-checked={checked}
      aria-label={label}
      onClick={() => onChange(!checked)}
    />
  );
}
const labels = {
  online: "在线",
  connecting: "连接中",
  offline: "等待连接",
  paused: "已暂停",
};
function ServicePathIcon({ peer }: { peer: Peer }) {
  const path = peer.transport;
  if (peer.status !== "online" || (path !== "direct" && path !== "relay" && path !== "mixed"))
    return null;
  const Icon = { direct: Link2, relay: Cloud, mixed: Split }[path];
  const label = "服务访问 · " + connectionLabel(peer);
  return (
    <span className={"servicePath " + path} role="img" title={label} aria-label={label}>
      <Icon aria-hidden="true" />
    </span>
  );
}
function connectionLabel(p: Peer) {
  if (p.status !== "online") return labels[p.status];
  switch (p.transport) {
    case "idle": return "等待访问";
    case "joining": return "正在建立服务通道";
    case "unknown": return "路径待确认";
    case "mixed": return "直连和中继";
    case "relay": return "已中继";
    case "direct": return "已直连";
    default: return "路径待确认";
  }
}
const size = (n: number) =>
  n < 1024
    ? n + " B"
    : n < 1048576
      ? (n / 1024).toFixed(1) + " KB"
      : (n / 1048576).toFixed(1) + " MB";
const speed = (p: Peer) =>
  `下载 ${size(p.downloadRate ?? 0)}/s · 上传 ${size(p.uploadRate ?? 0)}/s`;
const savings = (p: Peer) =>
  p.assets ? `本次连接已节省 ${size(p.saved ?? 0)}` : "未启用，需双方支持";
const describe = (s: Service) =>
  s.website
    ? siteDescription(s.domain ?? "", s.website)
    : s.protocol === "ping"
      ? s.ip + " · Ping"
      : (s.port
          ? formatTarget(s) +
            (s.domain && s.ip ? " · " + s.ip : "") +
            " · " +
            protoText(s.protocol)
          : kinds[kindOf(s)] +
            " · " +
            s.ip +
            " · 全部 " +
            protoText(s.protocol) +
            " 端口") + (s.ping ? " · Ping" : "");
function CopyField({ value }: { value: string }) {
  const [copied, setCopied] = useState(false);
  const ref = useRef<HTMLInputElement>(null);
  return (
    <div className="copy">
      <input
        ref={ref}
        readOnly
        value={value}
        onFocus={(e) => e.target.select()}
      />
      <button
        title={copied ? "已复制" : "复制"}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value);
          } catch {
            ref.current?.select();
            if (!document.execCommand("copy")) return;
          }
          setCopied(true);
          setTimeout(() => setCopied(false), 1600);
        }}
      >
        {copied ? (
          <>
            <Check /> 已复制
          </>
        ) : (
          <Copy />
        )}
      </button>
    </div>
  );
}
function Modal({
  title,
  close,
  children,
}: {
  title: string;
  close?: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (el?.showModal) el.showModal();
    else el?.setAttribute("open", "");
    return () => el?.close?.();
  }, []);
  return (
    <dialog
      ref={ref}
      onCancel={(e) => {
        e.preventDefault();
        close?.();
      }}
      aria-label={title}
    >
      <div className="row">
        <h2>{title}</h2>
        {close && (
          <button className="icon" onClick={close} aria-label="关闭">
            <X />
          </button>
        )}
      </div>
      {children}
    </dialog>
  );
}
const deviceNumber = (n: string) => n.replace(/(\d{3})(?=\d)/g, "$1 ");
function PairDevice({
  self,
  run,
  close,
}: {
  self: Device;
  run: Call;
  close: () => void;
}) {
  const [id, setId] = useState("");
  const [message, setMessage] = useState("");
  const [sending, setSending] = useState(false);
  const digits = id.replace(/\s/g, "");
  const valid = /^[1-9]\d{8}$/.test(digits);
  return (
    <Modal title="添加设备" close={sending ? undefined : close}>
      <form
        onSubmit={async (event) => {
          event.preventDefault();
          if (sending || !valid || digits === self.number) return;
          setSending(true);
          const sent = await run({
            action: "request",
            id: digits,
            message: message.trim(),
          });
          if (sent) close();
          else setSending(false);
        }}
      >
        <label>
          对方的设备 ID
          <input
            autoFocus
            required
            inputMode="numeric"
            autoComplete="off"
            aria-label="对方的设备 ID"
            placeholder="输入 9 位数字"
            value={id}
            disabled={sending}
            onChange={(e) => setId(e.target.value)}
          />
          {valid && digits === self.number && (
            <small role="alert">请输入另一台设备的 ID</small>
          )}
          {digits && !valid && <small>请填写完整的 9 位设备 ID</small>}
        </label>
        <label>
          <span className="row">
            验证消息（选填）
            <span className="count">{Array.from(message).length}/50</span>
          </span>
          <input
            aria-label="验证消息"
            placeholder="例如，我是家里的 Windows"
            value={message}
            disabled={sending}
            onChange={(e) =>
              setMessage(Array.from(e.target.value).slice(0, 50).join(""))
            }
          />
        </label>
        <small>
          申请保留 30 天。发送后可以关闭窗口，对方同意后自动配对。请核对设备
          ID，只添加可信设备。
        </small>
        <div className="actions">
          <button type="button" disabled={sending} onClick={close}>
            取消
          </button>
          <button
            className="primary"
            disabled={!valid || digits === self.number || sending}
          >
            {sending ? "正在发送…" : "发送申请"}
          </button>
        </div>
      </form>
    </Modal>
  );
}

function DeviceInbox({
  data,
  run,
  ask,
}: {
  data: State;
  run: Call;
  ask: (c: Confirmation) => void;
}) {
  const requests = data.requests ?? [];
  const incoming = requests.filter((r) => !r.outgoing);
  const outgoing = requests.filter((r) => r.outgoing);
  return (
    <section className="inbox" aria-label="设备申请">
      <div className="row numberLine">
        <span>本机设备 ID</span>
        {data.self.number ? (
          <CopyField value={deviceNumber(data.self.number)} />
        ) : (
          <span>{data.directoryError ? "暂不可用" : "正在获取…"}</span>
        )}
        <button className="text" onClick={() => run({ action: "syncdevices" })}>
          刷新申请
        </button>
      </div>
      {data.directoryError && (
        <small role="status">{data.directoryError}。已配对设备不受影响。</small>
      )}
      {!!incoming.length && (
        <div className="card requests">
          <h3>待处理申请 · {incoming.length}</h3>
          <small>
            请通过可信渠道核对
            ID。配对后自动接收对方授权的服务，你的共享仍需单独授权。
          </small>
          {incoming.map((r) => (
            <div className="row request" key={r.id}>
              <div className="grow">
                <strong>{r.name}</strong>
                <small>
                  {deviceNumber(r.number)} ·{" "}
                  {new Date(r.created * 1000).toLocaleString("zh-CN", {
                    hour12: false,
                  })}
                </small>
                {r.invalid ? (
                  <small>申请无效或已配对</small>
                ) : (
                  r.message && <div className="requestMessage">{r.message}</div>
                )}
              </div>
              <div className="actions">
                <button
                  className="text"
                  onClick={() =>
                    ask({
                      title: "屏蔽设备",
                      detail:
                        "将拒绝此申请，并屏蔽来自 " +
                        deviceNumber(r.number) +
                        " 的新申请。可在设置中解除。",
                      req: { action: "block", id: r.id },
                    })
                  }
                >
                  屏蔽
                </button>
                <button onClick={() => run({ action: "decline", id: r.id })}>
                  拒绝
                </button>
                <button
                  disabled={r.invalid}
                  className="primary"
                  onClick={() => run({ action: "approve", id: r.id })}
                >
                  同意
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
      {!!outgoing.length && (
        <div className="card requests">
          <h3>已发送 · {outgoing.length}</h3>
          {outgoing.map((r) => (
            <div className="row request" key={r.id}>
              <div className="grow">
                <strong>{deviceNumber(r.number)}</strong>
                <small>
                  等待对方同意 ·{" "}
                  {new Date((r.created + 30 * 86400) * 1000).toLocaleDateString(
                    "zh-CN",
                  )}{" "}
                  到期
                </small>
                {r.message && <div className="requestMessage">{r.message}</div>}
              </div>
              <button onClick={() => run({ action: "withdraw", id: r.id })}>
                撤回
              </button>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
function LocalCheck({ rule }: { rule: Rule }) {
  const [note, setNote] = useState("");
  return (
    <div className="row">
      <small className="grow">{note || "检测此电脑到目标的 TCP 连接"}</small>
      <button
        className="text"
        disabled={note === "检测中…"}
        onClick={async () => {
          setNote("检测中…");
          try {
            const v = await invoke<{ result?: string; error?: string }>(
              "direct",
              { request: { action: "probegrant", id: rule.id } },
            );
            setNote(v.result || v.error || "检测失败");
          } catch (e) {
            setNote(String(e));
          }
        }}
      >
        检测连接
      </button>
    </div>
  );
}
function Editor({
  rule,
  devices,
  run,
  close,
  stamp,
}: {
  rule: Rule | null;
  devices: Peer[];
  run: Call;
  close: () => void;
  stamp: string;
}) {
  const [initial] = useState(stamp);
  const [raw, setRaw] = useState(rule ? formatTarget(rule) : "");
  const [name, setName] = useState(rule?.name ?? "");
  const [peers, setPeers] = useState(rule?.peers ?? []);
  const [options, setOptions] = useState<ShareEdit>({
    website: rule?.website,
    protocol: rule?.protocol ?? (rule ? "" : undefined),
    ping: rule?.ping,
    pin: rule?.domain && !rule.dynamic ? rule.ip : undefined,
  });
  const [answers, setAnswers] = useState<string[]>(
    options.pin ? [options.pin] : [],
  );
  const [notice, setNotice] = useState("");
  const [working, setWorking] = useState(false);
  const seq = useRef(0);
  const lines = raw
    .split(/\r?\n/)
    .map((v) => v.trim())
    .filter(Boolean);
  const batch = lines.length > 1;
  const items: ShareDraft[] = [];
  let issue = "";
  if (lines.length > 48 || (rule && batch))
    issue = rule ? "编辑时只能填写一个地址" : "一次最多添加 48 项";
  else
    for (const line of lines) {
      try {
        const s = parseTarget(line, batch ? {} : options);
        if (items.some((d) => JSON.stringify(d) === JSON.stringify(s)))
          throw Error("地址重复");
        items.push(s);
      } catch (e) {
        issue =
          (batch ? "第 " + (items.length + 1) + " 行 · " : "") +
          (e as Error).message;
        break;
      }
    }
  const one = !batch ? items[0] : undefined;
  const w = one?.website;
  const wide = items.some((s) => !s.port && !s.website);
  const update = (v: ShareEdit) => {
    setOptions({ ...options, ...v });
    setPeers([]);
  };
  const invalid =
    !!issue ||
    !items.length ||
    !!(w && !w.http && !w.https) ||
    working ||
    initial !== stamp;
  async function save(draft: boolean) {
    if (invalid || (!draft && !peers.length)) return;
    setWorking(true);
    const result = await run({
      action: "batch",
      stamp: initial,
      items: items.map((s) => ({
        ...s,
        id: rule?.id ?? "",
        draft,
        peers: draft ? [] : peers,
        name:
          (!batch && name.trim()) ||
          Array.from(formatTarget(s)).slice(0, 48).join(""),
      })),
    });
    setWorking(false);
    if (result) close();
  }
  async function pin() {
    if (!one?.domain) return;
    const request = ++seq.current;
    update({ pin: undefined });
    setAnswers([]);
    setNotice("正在解析…");
    try {
      const ips = await invoke<string[]>("resolve_name", { name: one.domain });
      if (request !== seq.current) return;
      setAnswers(ips);
      setNotice(ips.length ? "" : "未找到可用地址");
      if (ips.length === 1) update({ pin: ips[0] });
    } catch (e) {
      if (request === seq.current) setNotice(String(e));
    }
  }
  return (
    <Modal
      title={rule?.id ? "编辑共享" : rule ? "复制共享" : "添加共享"}
      close={working ? undefined : close}
    >
      <form
        className="shareEditor"
        onSubmit={(e) => {
          e.preventDefault();
          void save(false);
        }}
      >
        <label>
          共享地址
          <textarea
            aria-label="共享地址"
            autoFocus
            rows={Math.min(5, Math.max(rule ? 1 : 2, lines.length))}
            spellCheck={false}
            placeholder={
              "网址、域名、IP 或网段" + (rule ? "" : "，每行一个地址")
            }
            maxLength={16384}
            value={raw}
            onChange={(e) => {
              seq.current++;
              setRaw(e.target.value);
              setAnswers([]);
              setNotice("");
              setPeers([]);
              setOptions(rule ? { protocol: rule.protocol ?? "" } : {});
            }}
          />
        </label>
        {!raw.trim() && (
          <small>
            例如 192.168.1.101:8087,8088、192.168.1.* 或 example.com
          </small>
        )}
        {issue ? (
          <small className="warn" role="alert">
            {issue}
          </small>
        ) : (
          !!items.length && (
            <div
              className={"scopePreview" + (wide ? " wide" : "")}
              aria-live="polite"
            >
              {batch && <b>已识别 {items.length} 项共享</b>}
              {items.map((s, i) => (
                <small key={i}>{preview(s)}</small>
              ))}
              {wide && (
                <small>
                  将开放所列范围内的全部所选协议端口。网段也包括以后加入的设备。
                </small>
              )}
              {lines.some((a) => /^https?:\/\/.+?\//i.test(a)) && (
                <small>共享覆盖整个端口，网址路径和参数不会保存。</small>
              )}
              {one?.ip &&
                ["localhost", "127.0.0.1", "::1"].includes(one.ip) && (
                  <small>
                    对方将以本机身份访问该端口，请确认服务有登录保护。
                  </small>
                )}
            </div>
          )
        )}
        {!batch && (
          <label>
            共享名称 <span>选填</span>
            <input
              aria-label="共享名称"
              value={name}
              maxLength={48}
              placeholder="默认使用地址"
              onChange={(e) => setName(e.target.value)}
            />
          </label>
        )}
        <fieldset>
          <legend>
            {devices.length ? "共享给" : "保存为草稿"}
            {peers.length ? " · " + peers.length : ""}
          </legend>
          {!devices.length && (
            <small>还没有配对设备。可先保存草稿，配对后再选择设备。</small>
          )}
          {devices.map((p) => (
            <label key={p.id} className="choice recipient">
              <input
                type="checkbox"
                checked={peers.includes(p.id)}
                onChange={() => setPeers(toggleValue(peers, p.id))}
              />
              <b className="grow">{p.name}</b>
              {p.number && <span>{deviceNumber(p.number)}</span>}
              <small className={p.status === "online" ? "present" : ""}>
                {p.paused
                  ? "已暂停"
                  : p.status === "online"
                    ? "在线"
                    : p.status === "connecting"
                      ? "连接中"
                      : "离线"}
              </small>
            </label>
          ))}
        </fieldset>
        {one && (
          <details className="shareAdvanced">
            <summary>高级设置</summary>
            {w ? (
              <>
                <div className="siteOptions">
                  {(["https", "http", "subdomains", "system"] as const).map(
                    (k, i) => (
                      <label className="choice" key={k}>
                        <input
                          type="checkbox"
                          checked={w[k]}
                          onChange={() =>
                            update({ website: { ...w, [k]: !w[k] } })
                          }
                        />
                        {
                          [
                            "HTTPS (443)",
                            "HTTP (80)",
                            "包含子域名",
                            "跟随系统代理",
                          ][i]
                        }
                      </label>
                    ),
                  )}
                </div>
                <small>
                  自定义端口或 UDP 请填写域名和端口，例如 example.com:443。
                </small>
                {(w.http || w.https) && (
                  <WebsiteCheck
                    key={one.domain + JSON.stringify(w)}
                    host={one.domain}
                    options={w}
                  />
                )}
              </>
            ) : (
              <>
                {!["localhost", "127.0.0.1", "::1"].includes(one.ip) && (
                  <div className="row protocol">
                    <span className="grow">网络协议</span>
                    <Select
                      label="网络协议"
                      value={one.protocol}
                      onChange={(value) =>
                        update({ protocol: value as Protocol })
                      }
                      options={[
                        { value: "", label: "TCP" },
                        { value: "udp", label: "UDP" },
                        { value: "both", label: "TCP + UDP" },
                      ]}
                    />
                  </div>
                )}
                {one.kind === "host" && (
                  <small>
                    只开放部分端口时，请在共享地址后加上端口，例如 {one.ip}
                    :80,443。
                  </small>
                )}
                {!one.port && (
                  <label className="choice">
                    <input
                      type="checkbox"
                      checked={one.ping}
                      onChange={() => update({ ping: !one.ping })}
                    />
                    允许 Ping（IPv4）
                  </label>
                )}
                {one.domain && !one.domain.startsWith("*.") && (
                  <>
                    <button type="button" onClick={pin}>
                      按域名解析固定地址
                    </button>
                    {answers.length > 0 && (
                      <Select
                        label="授权地址"
                        value={options.pin ?? ""}
                        onChange={(value) =>
                          update({ pin: value || undefined })
                        }
                        options={[
                          { value: "", label: "跟随域名解析" },
                          ...answers.map((a) => ({ value: a, label: a })),
                        ]}
                      />
                    )}
                    <small>
                      {notice || "固定到 IP 后，域名换址需要重新解析。"}
                    </small>
                  </>
                )}
                <small>
                  修改范围后请重新勾选设备。UDP 和 Ping 需要两端均升级。
                </small>
              </>
            )}
          </details>
        )}
        {batch && (
          <small>每行保存为独立共享。调整协议或网站选项时，请单独添加。</small>
        )}
        {initial !== stamp && (
          <small role="alert">共享列表已更新，请重新打开后核对。</small>
        )}
        <div className="actions">
          {!rule?.peers.length && (
            <button
              type="button"
              className={devices.length ? "text" : "primary draftOnly"}
              disabled={invalid}
              onClick={() => save(true)}
            >
              保存草稿
            </button>
          )}
          <button type="button" onClick={close} disabled={working}>
            取消
          </button>
          {!!devices.length && (
            <button className="primary" disabled={invalid || !peers.length}>
              {working
                ? "正在保存…"
                : rule?.id
                  ? "保存修改"
                  : batch
                    ? "共享 " + items.length + " 项"
                    : "确认共享"}
            </button>
          )}
        </div>
      </form>
    </Modal>
  );
}
function toggleValue(list: string[], id: string) {
  return list.includes(id) ? list.filter((v) => v !== id) : [...list, id];
}
function Permissions({
  peer,
  data,
  run,
  close,
  create,
  drafts,
}: {
  peer: Peer;
  data: State;
  run: Call;
  close: () => void;
  create: () => void;
  drafts: () => void;
}) {
  const [original] = useState(() =>
    data.rules.filter((r) => r.peers.includes(peer.id)).map((r) => r.id),
  );
  const [selection, select] = useState(original);
  const [stamp] = useState(data.stamp);
  const [saving, setSaving] = useState(false);
  const removed = original.filter((id) => !selection.includes(id)).length;
  const added = selection.filter((id) => !original.includes(id)).length;
  const rules = data.rules.filter((r) => r.peers.length);
  const title = "共享给 " + peer.name;
  const hasDrafts = data.rules.length > 0;
  if (stamp !== data.stamp || !data.peers.some((p) => p.id === peer.id)) {
    return (
      <Modal title={title} close={close}>
        <p className="confirmDetail" role="alert">
          设备或共享列表已更新，请重新打开并核对权限。
        </p>
        <div className="actions">
          <button onClick={close}>关闭</button>
        </div>
      </Modal>
    );
  }
  if (!rules.length) {
    return (
      <Modal title={title} close={close}>
        <div className="permissionEmpty">
          <div className="emptyFolder" aria-hidden="true">
            <FolderOpen />
            <span>{hasDrafts ? <Pencil /> : <Plus />}</span>
          </div>
          <h3>{hasDrafts ? "共享还在草稿中" : "还没有共享服务"}</h3>
          <p>
            {hasDrafts
              ? "打开草稿，选择允许访问的设备并确认共享。"
              : "添加网址、IP 或网段，再选择允许访问的设备。"}
          </p>
          <button className="primary" onClick={hasDrafts ? drafts : create}>
            {hasDrafts ? (
              <>
                查看草稿 <ArrowRight />
              </>
            ) : (
              <>
                <Plus />
                添加共享
              </>
            )}
          </button>
        </div>
      </Modal>
    );
  }
  const sources = data.peers
    .filter((p) => p.id !== peer.id)
    .flatMap((p) => {
      const count = rules.filter(
        (r) => r.peers.includes(p.id) && !selection.includes(r.id),
      ).length;
      return count
        ? [
            {
              value: p.id,
              label: p.name,
              detail:
                (p.number ? deviceNumber(p.number) + " · " : "") +
                "可补充 " +
                count +
                " 项",
            },
          ]
        : [];
    });
  const dirty = !!(added || removed);
  return (
    <Modal title={title} close={saving ? undefined : close}>
      <form
        className="permissionForm"
        onSubmit={async (e) => {
          e.preventDefault();
          if (saving || !dirty) return;
          setSaving(true);
          if (
            await run({ action: "permissions", id: peer.id, stamp, selection })
          )
            close();
          setSaving(false);
        }}
      >
        <div className="permissionHeading">
          <strong>共享服务</strong>
          <span>
            已选 {selection.length} / {rules.length}
          </span>
          {dirty && (
            <button
              type="button"
              className="text"
              disabled={saving}
              onClick={() => select(original)}
            >
              还原
            </button>
          )}
          {!!sources.length && (
            <div className="copyPermissions">
              <Select
                label="从其他设备复制权限"
                value=""
                disabled={saving}
                placeholder="从其他设备补充"
                options={sources}
                onChange={(id) =>
                  select([
                    ...selection,
                    ...rules
                      .filter(
                        (r) =>
                          r.peers.includes(id) && !selection.includes(r.id),
                      )
                      .map((r) => r.id),
                  ])
                }
              />
            </div>
          )}
        </div>
        <fieldset
          className="permissionList"
          aria-label="共享服务"
          disabled={saving}
        >
          {rules.map((r) => (
            <label className="choice" key={r.id}>
              <input
                type="checkbox"
                checked={selection.includes(r.id)}
                onChange={() => select(toggleValue(selection, r.id))}
              />
              <span className="grow">
                <b>{r.name}</b>
                <small>{describe(r)}</small>
              </span>
              {!r.enabled ? (
                <span className="ruleState">已停用</span>
              ) : (
                !r.available && <span className="ruleState">需检查</span>
              )}
            </label>
          ))}
        </fieldset>
        <div className="permissionHint" aria-live="polite">
          {dirty ? (
            <span>
              {[
                added ? "新增 " + added + " 项" : "",
                removed ? "移除 " + removed + " 项" : "",
              ]
                .filter(Boolean)
                .join(" · ")}
            </span>
          ) : (
            "勾选允许访问的服务，保存后生效。"
          )}
          {!!removed && (
            <span className="removeHint">保存后将断开被移除的访问。</span>
          )}
        </div>
        <div className="actions">
          <button type="button" onClick={close} disabled={saving}>
            取消
          </button>
          <button className="primary" disabled={saving || !dirty}>
            {saving ? "正在保存…" : "保存修改"}
          </button>
        </div>
      </form>
    </Modal>
  );
}
type Confirmation = {
  title: string;
  detail: string;
  req: Action;
};
function AccessBadge({ state }: { state: Status }) {
  return (
    <span
      className={"badge access-" + state + (state === "ready" ? " online" : "")}
    >
      {statusText[state]}
    </span>
  );
}
function CopyAddress({
  value,
  fail,
}: {
  value: string;
  fail: (s: string) => void;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      const field = document.createElement("textarea");
      field.value = value;
      field.className = "clipboardFallback";
      const focus = document.activeElement;
      document.body.append(field);
      try {
        field.select();
        if (!document.execCommand("copy")) throw Error();
      } catch {
        fail("复制失败，请展开服务查看地址。");
        return;
      } finally {
        field.remove();
        if (focus instanceof HTMLElement) focus.focus({ preventScroll: true });
      }
    }
    setCopied(true);
  }
  return (
    <button
      type="button"
      className="copyAddress"
      aria-label={"复制地址 " + value}
      title={copied ? "已复制" : "点击复制 " + value}
      onClick={copy}
    >
      <span>{value}</span>
      {copied ? <Check aria-label="已复制" /> : <Copy />}
    </button>
  );
}
const mayOpen = ({ service: s, status }: ReceivedItem) =>
  !s.protocol &&
  status === "ready" &&
  !isWildcard(s) &&
  s.port > 0 &&
  s.port !== 22;
const defaultHttps = (s: Remote) => [443, 8443, 9443].includes(s.port);
type ServiceActions = {
  peer: Peer;
  run: Call;
  active: boolean;
  fail: (s: string) => void;
};
function Entrance({
  group,
  ...props
}: ServiceActions & { group: ReceivedGroup }) {
  const { items, target, hint } = group;
  const multiple = items.length > 1;
  const [expanded, expand] = useState(false);
  const [selected, select] = useState("");
  const [schemes, setSchemes] = useState<Record<string, boolean>>({});
  const first = items[0];
  const main = first.service;
  const item = items.find((item) => item.service.id === selected) ?? first;
  const schemeFor = (s: Remote) => schemes[s.id] ?? defaultHttps(s);
  function openButton(item: ReceivedItem) {
    const s = item.service;
    if (!mayOpen(item)) return null;
    return (
      <button
        className="text"
        disabled={!!s.entry && !!s.domain}
        title={
          s.entry && s.domain
            ? "请展开查看保留域名的访问命令"
            : (schemeFor(s) ? "https://" : "http://") + endpointAddress(s)
        }
        onClick={() =>
          invoke("open_service", {
            peer: props.peer.id,
            id: s.id,
            https: schemeFor(s),
          }).catch((e) => props.fail(String(e)))
        }
      >
        打开 <ExternalLink />
      </button>
    );
  }
  // A website has a canonical root. Unrelated TCP ports need an explicit choice.
  const tcp = items.filter(({ service }) => !service.protocol);
  const primary =
    main.site || !multiple ? first : tcp.length === 1 ? tcp[0] : undefined;
  const parts = items.filter((i) => i.status === "ready").length;
  return (
    <div className="service">
      <div className="row serviceSummary">
        {main.domain ? <Globe /> : <Server />}
        <div className="grow">
          <b>{main.name}</b>
          <div className="serviceTarget">
            <CopyAddress key={target} value={target} fail={props.fail} />
            {hint && <small>· {hint}</small>}
          </div>
        </div>
        <AccessBadge state={group.status} />
        <div className="actions inline">
          {primary ? (
            openButton(primary)
          ) : !expanded && items.some(mayOpen) ? (
            <button className="text" onClick={() => expand(true)}>
              选端口
            </button>
          ) : null}
        </div>
        <button
          className="icon"
          aria-expanded={expanded}
          aria-label={main.name + " 的更多操作"}
          onClick={() => expand(!expanded)}
        >
          <ChevronDown />
        </button>
      </div>
      {expanded && (
        <div className="advanced">
          {multiple && (
            <>
              <div className="row partHeading">
                <b className="grow">接入详情</b>
                <small>
                  已接入 {parts} / {items.length}
                </small>
              </div>
              <div className="serviceParts">
                {items.map((part) => {
                  const s = part.service;
                  return (
                    <button
                      type="button"
                      key={s.id}
                      aria-pressed={item === part}
                      onClick={() => select(s.id)}
                    >
                      <span className="partProtocol">
                        {protoText(s.protocol)}
                      </span>
                      <span className="grow">
                        {formatTarget(s)}
                        {!s.port && s.protocol !== "ping" ? " · 全部端口" : ""}
                      </span>
                      <AccessBadge state={part.status} />
                    </button>
                  );
                })}
              </div>
              <div className="row partActions">
                <div className="grow">
                  <CopyAddress
                    key={item.service.id}
                    value={endpointAddress(item.service)}
                    fail={props.fail}
                  />
                </div>
                {openButton(item)}
              </div>
            </>
          )}
          <ServiceDetails
            {...props}
            s={item.service}
            ready={item.status === "ready"}
            canOpen={mayOpen(item)}
            https={schemeFor(item.service)}
            setHttps={(value) =>
              setSchemes({ ...schemes, [item.service.id]: value })
            }
          />
        </div>
      )}
    </div>
  );
}
function ServiceDetails({
  peer,
  s,
  run,
  active,
  ready,
  canOpen,
  https,
  setHttps,
}: ServiceActions & {
  s: Remote;
  ready: boolean;
  canOpen: boolean;
  https: boolean;
  setHttps: (value: boolean) => void;
}) {
  const wildcard = isWildcard(s);
  const originalReady = s.original === "ready";
  const label = wildcard
    ? "通配域名"
    : s.domain
      ? "原域名"
      : s.ip === "127.0.0.1" || s.ip === "::1"
        ? "原端口"
        : "原 IP";
  const current = formatTarget(s);
  const toggleOriginal = () =>
    run({
      action: "original",
      id: s.id,
      peer: peer.id,
      ip: s.ip,
      port: s.port,
      name: s.name,
      domain: s.domain ?? "",
      enabled: !s.original,
    });
  const api = (action: "entry" | "check") =>
    run({
      action,
      peer: peer.id,
      id: s.id,
      ...(action === "entry" ? { enabled: !s.entry } : {}),
    });
  const host = s.entry ? "127.0.0.1" : s.ip;
  const port = s.entry || s.port;
  const status = {
    checking: "正在检测 TCP 连接…",
    reachable: "TCP 连接成功",
    unreachable: "共享端无法连接目标",
    interrupted: "连接中断或超时",
  };
  const control =
    (!s.protocol || s.endpoint || !!s.domain) &&
    active &&
    s.port > 0 &&
    s.route !== "paused";
  const name = s.domain;
  const scheme = https ? "https" : "http";
  const issue =
    s.issue ||
    (s.original === "failed" || s.route === "failed"
      ? "请检查系统权限和地址冲突。"
      : "");
  return (
    <>
      {ready && (
        <small className="accessMethod">
          {s.entry
            ? "独立入口"
            : s.protocol === "ping"
              ? "IPv4 Ping"
              : !s.port
                ? "原地址"
                : label}
          {s.source ? " · " + s.source : ""}
        </small>
      )}
      {issue && <small className="issue">{issue}</small>}
      {ready && !s.port && !s.protocol && (
        <small>在浏览器或终端中输入目标 IP 和端口即可访问。</small>
      )}
      {s.original === "conflict" && (
        <small>
          {s.source ? "优先使用 " + s.source + "。" : "该地址有优先来源。"}
          可在设备列表调整访问顺序。
        </small>
      )}
      {control && (
        <>
          {canOpen && (
            <div className="row protocol">
              <small className="grow">浏览器打开方式</small>
              <Select label="网页协议" value={scheme} onChange={value => setHttps(value === "https")}
                options={[{value:"http", label:"HTTP"}, {value:"https", label:"HTTPS"}]} />
            </div>
          )}
          <div className="row tools">
            {s.protocol ? (
              <small className="grow">UDP 使用原地址接入</small>
            ) : wildcard ? (
              <small className="grow">此项仅匹配具体子域名，不含根域名。</small>
            ) : (
              <>
                <small className="grow">
                  {s.health ? status[s.health] : "TCP 连接尚未验证"}
                  {s.checked && s.health !== "checking"
                    ? " · " + new Date(s.checked * 1000).toLocaleTimeString()
                    : ""}
                </small>
                <button
                  className="text"
                  disabled={s.health === "checking"}
                  onClick={() => api("check")}
                >
                  检测连接
                </button>
              </>
            )}
            {(s.endpoint || !!name) && !s.entry && (
              <button className="text originalButton" onClick={toggleOriginal}>
                {s.original ? "暂停" + label + "接入" : "接入" + label}
              </button>
            )}
            {!s.protocol && !s.original && !wildcard && (
              <button className="text" onClick={() => api("entry")}>
                {s.entry ? "关闭独立入口" : "开启独立入口"}
              </button>
            )}
          </div>
          {!s.protocol && originalReady && !wildcard && (
            <div className="entry">
              <small>
                本机应用可用以下地址访问。
                {name ? "系统域名缓存可能需要时间刷新。" : ""}
                重连后会自动恢复。
              </small>
              <CopyField
                value={s.port === 22 ? current : scheme + "://" + current + "/"}
              />
            </div>
          )}
          {s.entry && (
            <div className="entry">
              <small>
                仅本机可用 · 此临时端口在断线、撤权或关闭远程访问后失效。
              </small>
              <CopyField value={"127.0.0.1:" + s.entry} />
              {https && s.port !== 22 && (
                <small>
                  独立入口不会更改 HTTPS 证书。请使用原服务域名校验证书。
                </small>
              )}
            </div>
          )}
          {!s.protocol && ready && !wildcard && s.port === 22 && (
            <CopyField
              value={
                s.entry
                  ? `ssh -o HostKeyAlias=linkx-${peer.id}-${s.id} -p ${port} 用户名@127.0.0.1`
                  : "ssh 用户名@" + (originalReady && name ? name : s.ip)
              }
            />
          )}
          {!s.protocol &&
            ready &&
            name &&
            !wildcard &&
            !originalReady &&
            s.port !== 22 && (
              <div className="entry">
                <small>
                  保留原域名和端口。独立入口或本机 DNS
                  不一致时，可用以下终端命令访问。
                </small>
                <CopyField
                  value={`curl --noproxy "${name}" --connect-to "${name}:${s.port}:${host}:${port}" "${scheme}://${name}:${s.port}/"`}
                />
              </div>
            )}
        </>
      )}
      {!s.entry && !s.original && s.route === "local" && (
        <small>
          本机已连接这个网段。为避免访问错误的设备，LinkX 没有接管此 IP。
        </small>
      )}
      {!s.entry && !s.original && s.route === "shadowed" && (
        <small>
          {s.source
            ? "优先使用 " + s.source + "。"
            : "此范围已有更优先的规则。"}
          可在设备列表调整访问顺序。
        </small>
      )}
    </>
  );
}
function NetworkPanel({ access, run }: { access: State["access"]; run: Call }) {
  const enabled = access.enabled ?? access.phase !== "off";
  return (
    <div className="network">
      <div className="row">
        <div className="grow">
          <h3>远程访问</h3>
          <small>
            开启后，可用原地址访问已连接设备授权给你的服务。新增服务会自动接入。关闭后，你对外共享的服务仍可用。
          </small>
        </div>
        <Switch
          aria-label="远程访问"
          checked={enabled}
          onChange={(enabled) => run({ action: "network", enabled })}
        />
      </div>
      <small>
        接入会临时调整系统路由和域名解析。未共享的 IP
        端口尝试走本机网络，域名映射仍可能影响其他端口。
      </small>
      {access.component && (
        <div className="component">
          <div className="row">
            <div className="grow">
              <b>网络组件</b> ·{" "}
              {
                {
                  missing: "未安装",
                  ready: "已安装",
                  stopped: "未运行",
                  update: "需要更新",
                  working: "正在处理…",
                }[access.component]
              }
              <small>
                {access.manage
                  ? "首次安装或更新需要管理员授权。日常使用由系统自动管理。"
                  : "随 Windows 客户端安装和卸载。日常使用由系统自动管理。"}
              </small>
            </div>
            {access.manage &&
              access.component !== "working" &&
              access.phase === "off" && (
                <>
                  {access.component !== "ready" && (
                    <button
                      onClick={() =>
                        run({ action: "component", enabled: true })
                      }
                    >
                      {
                        { missing: "安装", stopped: "修复", update: "更新" }[
                          access.component
                        ]
                      }
                      组件
                    </button>
                  )}
                  {!enabled && access.component !== "missing" && (
                    <button
                      className="text danger"
                      onClick={() =>
                        run({ action: "component", enabled: false })
                      }
                    >
                      卸载组件
                    </button>
                  )}
                </>
              )}
          </div>
          {access.manage && enabled && access.component === "ready" && (
            <small>如需卸载组件，请先关闭远程访问。</small>
          )}
          {access.componentError && (
            <small role="alert">{access.componentError}</small>
          )}
        </div>
      )}
      {access.note && (
        <div className="warn">
          {access.note}
          {access.phase === "off" && enabled && (
            <button
              className="text"
              onClick={() => run({ action: "network", enabled: true })}
            >
              重新尝试
            </button>
          )}
        </div>
      )}
    </div>
  );
}
export default function App() {
  const [data, setData] = useState<State>();
  const [page, setPage] = useState(0);
  const [logFilter, setLogFilter] = useState(0);
  const [logOrigin, setLogOrigin] = useState("");
  const drag = useRef("");
  const [over, setOver] = useState("");
  const [expanded, setExpanded] = useState<string[]>(() => {
    try {
      const v = JSON.parse(localStorage.getItem("linkx.openDevices") || "[]");
      return Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
    } catch {
      return [];
    }
  });
  const listTop = useRef(0);
  const [detailQuery, setDetailQuery] = useState("");
  const [details, setDetails] = useState("");
  const [deviceOptions, setDeviceOptions] = useState(false);
  const main = useRef<HTMLElement>(null);
  const [error, fail] = useState("");
  const [adding, setAdding] = useState(false);
  const [permissions, setPermissions] = useState<Peer>();
  const [shareFilter, setShareFilter] = useState(0);
  const [menu, setMenu] = useState("");
  const [edit, setEdit] = useState<Rule | null | undefined>();
  const [rename, setRename] = useState<Device>();
  const [ask, setAsk] = useState<Confirmation>();
  const [auto, setAuto] = useState<boolean>();
  const lastRevision = useRef(-1);
  const [query, setQuery] = useState("");
  const busy = useRef(false);
  const run: Call = async (request) => {
    const user = request.action !== "state";
    if (user && busy.current) return;
    if (user) {
      busy.current = true;
      fail("");
    }
    try {
      const v = await invoke<State>("direct", { request });
      if (v?.error) {
        fail(v.error);
        return;
      }
      if (!v?.self) return;
      if (v.revision < lastRevision.current) return v;
      lastRevision.current = v.revision;
      setData(v);
      return v;
    } catch (e) {
      fail(String(e));
    } finally {
      if (user) busy.current = false;
    }
  };
  useEffect(() => {
    let mounted = true;
    let timer: number;
    async function poll() {
      await run({ action: "state" });
      if (mounted) timer = window.setTimeout(poll, 1100);
    }
    poll();
    return () => {
      mounted = false;
      clearTimeout(timer);
    };
  }, []);
  useEffect(() => {
    if (page === 3)
      invoke<boolean>("startup", { enabled: null })
        .then(setAuto)
        .catch((e) => fail(String(e)));
  }, [page]);
  const alert = error && (
    <div role="alert" className="warn row">
      {error}
      <button className="icon" onClick={() => fail("")}>
        <X />
      </button>
    </div>
  );
  if (!data)
    return <div className="loading">{alert || "正在读取本机设备…"}</div>;
  const { self, peers, rules, logs } = data;
  const online = peers.filter((p) => p.status === "online");
  const shared = rules.filter((r) => r.enabled && r.available);
  const visitors = online.filter(p => p.sharing?.recent || p.sharing?.open)
    .sort((a, b) => (b.sharing?.upload ?? 0) - (a.sharing?.upload ?? 0));
  const upload = visitors.reduce((sum, p) => sum + (p.sharing?.upload ?? 0), 0);
  const byPeer = new Map(
    peers.map((p) => [p.id, receivedGroups(p.services, data.access)]),
  );
  const services = online.flatMap((p) => byPeer.get(p.id) ?? []);
  function go(n: number) {
    setPage(n);
    setShareFilter(0);
    setMenu("");
    main.current?.scrollTo?.(0, 0);
    setDetails("");
    fail("");
    setQuery("");
  }
  function addDevice() {
    go(0);
    setAdding(true);
  }
  function addShare() {
    setEdit(null);
  }
  function toggle(id: string) {
    const next = expanded.includes(id)
      ? expanded.filter((x) => x !== id)
      : [...expanded, id];
    const valid = next.filter((id) => peers.some((p) => p.id === id));
    setExpanded(valid);
    try {
      localStorage.setItem("linkx.openDevices", JSON.stringify(valid));
    } catch {
      /* in-memory preference */
    }
  }
  const detail = peers.find((p) => p.id === details);
  function showDetail(id: string, settings = false) {
    setDeviceOptions(settings);
    if (id) listTop.current = main.current?.scrollTop || 0;
    setDetails(id);
    setDetailQuery("");
    requestAnimationFrame(() =>
      main.current?.scrollTo?.(0, id ? 0 : listTop.current),
    );
  }
  const sources: (Peer | null)[] = [...peers];
  sources.splice(data.localRank ?? 0, 0, null);
  function order(from: number, to: number) {
    if (from < 0 || to < 0 || to >= sources.length || from === to) return;
    const ids = sources.map((p) => p?.id ?? self.id);
    ids.splice(to, 0, ids.splice(from, 1)[0]);
    run({ action: "order", peers: ids });
  }
  const empty = (title: string, detail: string) => (
    <div className="empty">
      <span className="tile">
        {page === 0 ? <Cable /> : page === 1 ? <FolderOpen /> : <Clock3 />}
      </span>
      <h3>{title}</h3>
      <p>{detail}</p>
    </div>
  );
  const enabled = data.access.enabled ?? data.access.phase !== "off";
  const received = services.filter((group) => group.status === "ready").length;
  const partial = services.filter((group) => group.status === "partial").length;
  const intro = [
    peers.length
      ? peers.length +
        " 台远端设备 · " +
        online.length +
        " 台在线 · 已接入 " +
        received +
        " 项服务" +
        (partial ? " · 部分接入 " + partial + " 项" : "")
      : "连接其他电脑，使用对方共享的服务",
    rules.length
      ? "已开启 " + shared.length + " 项共享 · " +
        new Set(shared.flatMap(r => r.peers)).size + " 台设备已授权"
      : "选择要开放的地址，以及允许访问的设备",
    "仅在本机保存最近 200 条记录，不记录通信内容。",
    "管理这台电脑的名称、远程访问和启动方式。",
  ];
  const filter = detail ? detailQuery : query;
  const setFilter = detail ? setDetailQuery : setQuery;
  const term = filter.trim().toLowerCase();
  const matches = (...parts: string[]) =>
    parts.some((v) => v.toLowerCase().includes(term));
  const visible = sources
    .map((p, i) => {
      const all = p ? (byPeer.get(p.id) ?? []) : [];
      const items =
        !term ||
        (p &&
          !detail &&
          matches(p.name, p.number ?? "", deviceNumber(p.number ?? "")))
          ? all
          : all.filter(
              (group) =>
                matches(group.target, group.hint) ||
                group.items.some(({ service: s }) =>
                  matches(
                    s.name,
                    s.ip,
                    s.domain || "",
                    describe(s),
                    endpointAddress(s),
                  ),
                ),
            );
      return { p, i, items, total: all.length };
    })
    .filter(({ p, items }) =>
      detail
        ? p?.id === detail.id
        : p
          ? matches(p.name, p.number ?? "", deviceNumber(p.number ?? "")) ||
            items.length
          : matches(self.name, "本机", "本地网络"),
    );
  const granted = (r: Rule) =>
    peers
      .filter((p) => r.peers.includes(p.id))
      .map((p) => p.name)
      .join("、");
  const groups = [
    rules,
    shared,
    rules.filter((r) => !r.enabled && r.peers.length),
    rules.filter((r) => !r.peers.length),
    rules.filter((r) => r.enabled && !r.available),
  ];
  const index = groups[shareFilter].length ? shareFilter : 0;
  const visibleRules = groups[index].filter((r) =>
    matches(r.name, describe(r), granted(r)),
  );
  const modal = permissions || adding || edit !== undefined || rename || ask;
  const filteredLogs = logs.filter(({ event }) =>
    !logFilter || event.startsWith(logFilter === 1 ? "本机访问 · " : "对方访问 · "),
  );
  const activity = (limit: number) => (
    <section className="card">
      {filteredLogs.slice(0, limit).map((v, i) => (
        <div className="log" key={i}>
          <Clock3 />
          <div>
            <b>
              {v.event.replace(
                /新连接已切换到 EasyTier 直连/g,
                "新连接已切换到直连",
              )}
            </b>
            <small>{v.device}</small>
          </div>
          <time>
            {new Date(v.at * 1000).toLocaleString("zh-CN", { hour12: false })}
          </time>
        </div>
      ))}
    </section>
  );
  return (
    <div className="shell">
      <aside>
        <div className="brand">
          <span>
            <Link2 />
          </span>
          Link<strong>X</strong>
        </div>
        <nav>
          {pages.map((name, i) => {
            if (i === 2) return null;
            const Icon = icons[i];
            return (
              <button
                key={name}
                aria-current={i === (page === 2 ? (logOrigin ? 0 : 1) : page) ? "page" : undefined}
                onClick={() => go(i)}
              >
                <Icon />
                {name}
                {i === 0 && online.length > 0 && <em>{online.length}</em>}
              </button>
            );
          })}
        </nav>
        <button className="asideFoot" onClick={() => go(3)} title={self.name}>
          <Laptop />
          <span className="grow">
            <b>{self.name}</b>
            <small>本机 · v{version}</small>
          </span>
        </button>
      </aside>
      <main ref={main}>
        <header>
          <div className="grow">
            {page === 2 ? (
              <button className="text back" onClick={() => {
                go(logOrigin ? 0 : 1);
                if (logOrigin) showDetail(logOrigin);
              }}>
                <ArrowLeft />{logOrigin ? "返回设备详情" : "返回我的共享"}
              </button>
            ) : detail ? (
              <button className="text back" onClick={() => showDetail("")}>
                <ArrowLeft />
                返回我的设备
              </button>
            ) : null}
            <h1>{detail ? "设备详情" : pages[page]}</h1>
            {!detail && <p>{intro[page]}</p>}
          </div>
          {page === 0 && !detail && (
            <button className="primary" onClick={addDevice}>
              <Plus />
              添加设备
            </button>
          )}
          {page === 1 && (
            <button className="primary" onClick={addShare}>
              <Plus />
              添加共享
            </button>
          )}
          {(page === 1 || detail) && (
            <button className="historyLink" onClick={() => {
              setLogOrigin(detail?.id ?? "");
              setLogFilter(0);
              go(2);
            }}>
              <History />访问记录
            </button>
          )}
          {page === 2 && !!logs.length && (
            <button
              onClick={() =>
                setAsk({
                  title: "清空访问记录",
                  detail: "将删除本机保存的全部访问记录。",
                  req: { action: "clear" },
                })
              }
            >
              清空记录
            </button>
          )}
        </header>
        {!modal && alert}
        {page === 0 && !detail && (
          <DeviceInbox data={data} run={run} ask={setAsk} />
        )}
        {page === 0 &&
          (!enabled ||
            data.access.note ||
            data.access.phase === "starting") && (
            <div className="notice row">
              <CircleAlert />
              <span className="grow">
                {!enabled
                  ? "远程访问已关闭，你的共享仍然有效。"
                  : data.access.note || "正在接入服务，请留意系统授权提示。"}
              </span>
              <button className="text" onClick={() => go(3)}>
                查看设置
              </button>
            </div>
          )}
        {((page === 0 && !!peers.length) || (page === 1 && !!rules.length)) && (
          <div className="bar row">
            <label className="search">
              <Search />
              <input
                aria-label={page ? "搜索共享" : "搜索设备或服务"}
                placeholder={
                  page
                    ? "搜索共享、地址或授权设备"
                    : detail
                      ? "搜索此设备的服务或地址"
                      : "搜索设备、服务或地址"
                }
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
              />
            </label>
            {filter && (
              <button
                aria-label="清空搜索"
                className="icon"
                onClick={() => setFilter("")}
              >
                <X />
              </button>
            )}
          </div>
        )}
        {page === 0 && (
          <>
            {peers.length > 0 && !detail && (
              <div className="priorityHint">
                {term
                  ? "搜索结果保留原优先级，清空搜索后可调整顺序。"
                  : "同一地址和端口优先使用排在前面的设备。拖动左侧手柄或使用上下箭头调整顺序。"}
              </div>
            )}
            {!peers.length &&
              !data.requests?.length &&
              !term &&
              empty(
                "连接第一台设备",
                "点击「添加设备」，输入对方的设备 ID。双方无需同时在线。",
              )}
            {!visible.length &&
              empty("没有匹配的设备或服务", "试试其他名称、域名或 IP 地址。")}
            {visible.map(({ p, i, items, total }) => {
              const id = p?.id ?? self.id;
              const name = p?.name ?? "本地网络";
              const movable = !term && !detail && sources.length > 1;
              const open = !!detail || !!term || expanded.includes(id);
              const hasItems = !!p && items.length > 0;
              const preview = detail || term ? items : items.slice(0, 5);
              const identity = (
                <>
                  <span className="tile">{p ? <Monitor /> : <Laptop />}</span>
                  <span className="grow">
                    <b>
                      {p?.name ?? self.name}
                      {!p && <em>本机</em>}
                    </b>
                    <small>
                      {p
                        ? p.noAccess
                          ? "已暂停接收"
                          : "收到 " + total + " 项服务"
                        : "本地网络"}
                    </small>
                  </span>
                  {hasItems && !term && !detail && (
                    <ChevronDown className="caret" />
                  )}
                </>
              );
              return (
                <section
                  key={id}
                  className={
                    "card device source " +
                    (p ? "" : "localNetwork ") +
                    (over === id ? "dropTarget" : "")
                  }
                  onDragOver={(e) => {
                    if (movable && drag.current) {
                      e.preventDefault();
                      setOver(id);
                    }
                  }}
                  onDrop={(e) => {
                    e.preventDefault();
                    if (movable && drag.current)
                      order(
                        sources.findIndex(
                          (x) => (x?.id ?? self.id) === drag.current,
                        ),
                        i,
                      );
                    drag.current = "";
                    setOver("");
                  }}
                >
                  <div className="row head">
                    {!detail && (
                      <>
                        <span
                          className="handle"
                          draggable={movable}
                          title={movable ? "拖动调整优先级" : undefined}
                          onDragStart={(e) => {
                            if (!movable) return;
                            drag.current = id;
                            e.dataTransfer.effectAllowed = "move";
                            e.dataTransfer.setData("text/plain", id);
                          }}
                          onDragEnd={() => {
                            drag.current = "";
                            setOver("");
                          }}
                        >
                          <GripVertical />
                          <span aria-label={"优先级 " + (i + 1)}>
                            {String(i + 1).padStart(2, "0")}
                          </span>
                        </span>
                        {movable && (
                          <span className="move">
                            <button
                              aria-label={"上移" + name}
                              disabled={!i}
                              onClick={() => order(i, i - 1)}
                            >
                              <ArrowUp />
                            </button>
                            <button
                              aria-label={"下移" + name}
                              disabled={i === sources.length - 1}
                              onClick={() => order(i, i + 1)}
                            >
                              <ArrowDown />
                            </button>
                          </span>
                        )}
                      </>
                    )}
                    {hasItems && !term && !detail ? (
                      <button
                        className="identity grow"
                        aria-label={(open ? "收起" : "展开") + name + "的服务"}
                        aria-expanded={open}
                        onClick={() => toggle(id)}
                      >
                        {identity}
                      </button>
                    ) : (
                      <div className="identity grow">{identity}</div>
                    )}
                    {p && (
                      <span className={"badge " + p.status}>
                        {labels[p.status]}
                        {p.status === "online" && p.latency > 0
                          ? " · " + p.latency + " ms"
                          : ""}
                        <ServicePathIcon peer={p} />
                      </span>
                    )}
                    {p && (
                      <button
                        className="icon settingsButton"
                        aria-expanded={detail ? deviceOptions : undefined}
                        aria-label={p.name + " 的设备设置"}
                        title="设备设置"
                        onClick={() =>
                          detail
                            ? setDeviceOptions(!deviceOptions)
                            : showDetail(id, true)
                        }
                      >
                        <SlidersHorizontal />
                      </button>
                    )}
                  </div>
                  {p && detail && (
                    <>
                      {deviceOptions && (
                        <div className="options">
                          <div className="row">
                            <small className="grow">
                              {p.number
                                ? "设备 ID · " + deviceNumber(p.number) + " · "
                                : ""}
                              共享给对方{" "}
                              {
                                shared.filter((r) => r.peers.includes(p.id))
                                  .length
                              }{" "}
                              项
                            </small>
                            <button
                              className="text permissionsButton"
                              onClick={() => setPermissions(p)}
                            >
                              管理共享权限
                            </button>
                            <button
                              className="text"
                              onClick={() => setRename(p)}
                            >
                              <Pencil />
                              修改备注
                            </button>
                          </div>
                          <div className="row">
                            <span className="grow">保持连接</span>
                            <Switch
                              aria-label="保持连接"
                              checked={!p.paused}
                              onChange={(enabled) =>
                                run({ action: "enable", id: p.id, enabled })
                              }
                            />
                          </div>
                          <div className="row receive">
                            <span className="grow">接收这台设备共享的服务</span>
                            <Switch
                              checked={!p.noAccess}
                              aria-label="接收共享"
                              onChange={(enabled) =>
                                run({ action: "receive", id: p.id, enabled })
                              }
                            />
                          </div>
                          <div className="row">
                            <small className="grow traffic">
                              <ArrowUpRight />
                              {size(p.sent)}
                              <ArrowDownLeft />
                              {size(p.received)}
                            </small>
                            <button
                              className="text danger"
                              onClick={() =>
                                setAsk({
                                  title: "移除设备",
                                  detail:
                                    "将断开与 " +
                                    p.name +
                                    " 的连接并撤销其全部权限。再次连接需要重新配对。",
                                  req: { action: "forget", id: p.id },
                                })
                              }
                            >
                              <Trash2 />
                              移除设备
                            </button>
                          </div>
                        </div>
                      )}

                      <details className="diagnostics">
                        <summary>连接诊断</summary>
                        <dl>
                          <dt>对端版本</dt>
                          <dd>
                            {p.version
                              ? "LinkX " + p.version
                              : p.status === "online"
                                ? "对端未报告版本"
                                : "等待对端连接"}
                          </dd>
                          <dt>服务访问</dt>
                          <dd>
                            {connectionLabel(p)}
                            {p.status === "online" && p.latency > 0
                              ? " · " + p.latency + " ms"
                              : ""}
                          </dd>
                          {p.status === "online" && (
                            <>
                              <dt>传输速率</dt>
                              <dd>{speed(p)}</dd>
                              <dt>静态资源压缩</dt>
                              <dd>{savings(p)}</dd>
                            </>
                          )}
                          <dt>授权同步</dt>
                          <dd>
                            {p.status === "online"
                              ? p.control || "等待同步"
                              : "未连接"}
                          </dd>

                          <dt>最近异常</dt>
                          <dd>{p.pathFailure || p.note || "暂无记录"}</dd>
                        </dl>
                        {p.status === "online" && p.localReport && (
                          <PathDiagnostics
                            local={p.localReport}
                            remote={p.remoteReport}

                            summary={[
                              `LinkX ${version} / 对端 ${p.version || "未知版本"}`,
                              "服务访问 " +
                                connectionLabel(p) +
                                (p.latency > 0
                                  ? " · " + p.latency + " ms"
                                  : ""),
                              p.control && "授权同步 " + p.control,
                              "传输速率 " + speed(p),
                              "静态资源压缩 " + savings(p),

                              p.pathFailure && "最近异常 " + p.pathFailure,
                            ]
                              .filter(Boolean)
                              .join("\n")}
                          />
                        )}
                      </details>
                      {p.note && <p className="note">{p.note}</p>}
                    </>
                  )}
                  {p && detail && !items.length && (
                    <div className="deviceBlank">
                      {term ? "没有匹配的服务，请尝试其他名称或地址。" :
                        p.status === "online" ? "对方还没有共享服务给你。" : "设备上线后可查看对方共享的服务。"}
                    </div>
                  )}
                  {p &&
                    open &&
                    preview.map((group) => (
                      <Entrance
                        key={group.key}
                        group={group}
                        peer={p}
                        run={run}
                        fail={fail}
                        active={enabled && data.access.phase === "ready"}
                      />
                    ))}
                  {open && items.length > preview.length && (
                    <button
                      className="text moreServices"
                      onClick={() => showDetail(id)}
                    >
                      查看全部 {items.length} 项服务 <ArrowRight />
                    </button>
                  )}
                </section>
              );
            })}
          </>
        )}
        {page === 1 && (
          <>
            {!!shared.length && (
              <details className="usage card">
                <summary>
                  <span>{visitors.filter(p => p.sharing?.recent).length} 台正在访问</span>
                  <span>上传 {size(upload)}/s</span>
                  <span>查看用量</span>
                </summary>
                <small>按最近 10 秒有数据传输的设备计数，上传为近 5 秒平均值。</small>
                {!visitors.length && <small>当前没有设备在使用共享服务。</small>}
                {visitors.map(p => (
                  <div className="row" key={p.id}>
                    <b className="grow">{p.name}</b>
                    <span>{p.sharing?.recent ? "正在访问" : "保持连接"}</span>
                    <span>{p.sharing?.open ?? 0} 条连接</span>
                    <span>{size(p.sharing?.upload ?? 0)}/s</span>
                  </div>
                ))}
              </details>
            )}
            {!!rules.length && (
              <div className="shareFilters">
                {["全部", "共享中", "已停用", "草稿", "需检查"].map(
                  (title, i) =>
                    (i < 3 || groups[i].length > 0) && (
                      <button
                        key={title}
                        aria-pressed={index === i}
                        disabled={!groups[i].length}
                        onClick={() => {
                          setShareFilter(i);
                          setMenu("");
                        }}
                      >
                        {title} <span>{groups[i].length}</span>
                      </button>
                    ),
                )}
              </div>
            )}
            {!rules.length
              ? empty(
                  "还没有共享服务",
                  "粘贴地址，选择允许访问的设备。可一次添加多个地址。",
                )
              : !visibleRules.length &&
                empty("没有匹配的共享", "试试其他名称或地址。")}
            <div className="shareList">
              {visibleRules.map((r) => {
                const open = menu === r.id;
                const status = !r.peers.length
                  ? "草稿"
                  : !r.enabled
                    ? "已停用"
                    : r.available
                      ? "共享中"
                      : "需检查";
                const names = granted(r);
                return (
                  <section key={r.id} className="device share compactShare">
                    <div className="row">
                      <button
                        className="shareTarget grow"
                        aria-label={"编辑 " + r.name}
                        onClick={() => {
                          setMenu("");
                          setEdit(r);
                        }}
                      >
                        <span className="tile">
                          {r.domain ? <Globe /> : <Server />}
                        </span>
                        <span className="grow">
                          <b>{r.name}</b>
                          <small>{describe(r)}</small>
                        </span>
                      </button>
                      <span className="sharePeers" title={names}>
                        {r.peers.length > 2
                          ? peers.find((p) => r.peers.includes(p.id))?.name +
                            " 等 " +
                            r.peers.length +
                            " 台"
                          : names || "未授权"}
                      </span>
                      <span
                        className={
                          "badge " + (status === "共享中" ? "online" : "")
                        }
                      >
                        {status}
                      </span>
                      {r.peers.length > 0 ? (
                        <Switch
                          aria-label={"开启共享 " + r.name}
                          checked={r.enabled}
                          onChange={(enabled) =>
                            run({ action: "toggle", id: r.id, enabled })
                          }
                        />
                      ) : (
                        <span className="toggleSpace" />
                      )}
                      <button
                        className="icon"
                        aria-label={r.name + " 的共享操作"}
                        aria-expanded={open}
                        onClick={() => setMenu(open ? "" : r.id)}
                      >
                        •••
                      </button>
                    </div>
                    {status === "需检查" && (
                      <small className="warn">
                        网络已变化，请检查 VPN 或编辑共享重新确认。
                      </small>
                    )}
                    {open && (
                      <div className="shareActions">
                        <div className="row">
                          <small className="grow">
                            {names || "尚未授权设备"}
                          </small>
                          <button
                            type="button"
                            className="text"
                            onClick={() => setEdit(r)}
                          >
                            编辑
                          </button>
                          <button
                            type="button"
                            className="text"
                            onClick={() =>
                              setEdit({
                                ...r,
                                id: "",
                                name: (r.name + " 副本").slice(0, 48),
                                peers: [],
                              })
                            }
                          >
                            复制
                          </button>
                          <button
                            type="button"
                            className="text danger"
                            onClick={() =>
                              setAsk({
                                title: "删除共享",
                                detail:
                                  "将立即停止共享 " +
                                  r.name +
                                  " 并删除该规则。",
                                req: { action: "remove", id: r.id },
                              })
                            }
                          >
                            <Trash2 />
                            删除
                          </button>
                        </div>
                        {r.website && r.domain ? (
                          <WebsiteCheck host={r.domain} options={r.website} />
                        ) : (
                          r.port > 0 &&
                          r.protocol !== "udp" &&
                          !r.domain?.startsWith("*.") && <LocalCheck rule={r} />
                        )}
                      </div>
                    )}
                  </section>
                );
              })}
            </div>
          </>
        )}
        {page === 2 && <>
          {!!logs.length && <div className="shareFilters" aria-label="访问方向">
            {["全部", "我访问的", "访问我的"].map((title, i) =>
              <button key={title} aria-pressed={i === logFilter}
                onClick={() => setLogFilter(i)}>{title}</button>)}
          </div>}
          {filteredLogs.length ? activity(200)
            : logFilter && logs.length
              ? empty(logFilter === 1 ? "还没有访问其他设备的记录" : "还没有其他设备访问你的记录", "选择「全部」查看其他活动。")
              : empty("暂无记录", "建立连接或访问服务后，活动会显示在这里。")}
        </>}
        {page === 3 && (
          <>
            <h2 className="groupTitle">本机信息</h2>
            <section className="card settings">
              <div className="row">
                <span className="tile">
                  <Laptop />
                </span>
                <h3 className="grow">{self.name}</h3>
                <button onClick={() => setRename(self)}>修改名称</button>
              </div>
              <details>
                <summary>查看设备 ID</summary>
                {self.number ? (
                  <CopyField value={deviceNumber(self.number)} />
                ) : (
                  <small>尚未获取设备 ID</small>
                )}
              </details>
            </section>
            {!!data.blocked?.length && (
              <>
                <h2 className="groupTitle">已屏蔽的设备</h2>
                <section className="card settings">
                  {data.blocked.map((number) => (
                    <div className="row" key={number}>
                      <span className="grow">{deviceNumber(number)}</span>
                      <button
                        onClick={() => run({ action: "unblock", id: number })}
                      >
                        解除屏蔽
                      </button>
                    </div>
                  ))}
                </section>
              </>
            )}
            <h2 className="groupTitle">连接与启动</h2>
            <section className="card settings">
              <NetworkPanel access={data.access} run={run} />
              <div className="row setting">
                <div className="grow">
                  <h3>登录系统时启动</h3>
                  <small>
                    登录后在后台自动重连。关闭窗口仍会保持连接，退出 LinkX
                    才会停止访问和共享。
                  </small>
                </div>
                {auto !== undefined && (
                  <Switch
                    aria-label="登录系统时启动"
                    checked={auto}
                    onChange={(enabled) =>
                      invoke<boolean>("startup", { enabled })
                        .then(setAuto)
                        .catch((e) => fail(String(e)))
                    }
                  />
                )}
              </div>
              <div className="row setting">
                <LockKeyhole />
                <div className="grow">
                  <h3>优先直连</h3>
                  <small>
                    直连失败时自动切换到加密中继。设备之间的通信始终端到端加密。
                  </small>
                </div>
              </div>
            </section>
          </>
        )}
      </main>
      {adding && (
        <PairDevice
          run={run}
          self={self}
          close={() => {
            setAdding(false);
            fail("");
          }}
        />
      )}
      {permissions && (
        <Permissions
          data={data}
          peer={permissions}
          run={run}
          close={() => { setPermissions(undefined); fail(""); }}
          create={() => { setPermissions(undefined); fail(""); addShare(); }}
          drafts={() => { setPermissions(undefined); go(1); setShareFilter(3); }}
        />
      )}
      {edit !== undefined && (
        <Editor
          rule={edit}
          stamp={data.stamp}
          devices={peers}
          run={run}
          close={() => { setEdit(undefined); fail(""); }}
        />
      )}
      {rename && (
        <Modal
          title={rename.id === self.id ? "修改设备名称" : "修改设备备注"}
          close={() => setRename(undefined)}
        >
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              if (
                await run({
                  action: "rename",
                  id: rename.id,
                  name: rename.name,
                })
              )
                setRename(undefined);
            }}
          >
            <label>
              {rename.id === self.id ? "设备名称" : "设备备注"}
              <input
                autoFocus
                aria-label={rename.id === self.id ? "设备名称" : "设备备注"}
                maxLength={48}
                required
                value={rename.name}
                onChange={(e) => setRename({ ...rename, name: e.target.value })}
              />
            </label>
            <div className="actions">
              <button type="button" onClick={() => setRename(undefined)}>取消</button>
              <button className="primary" disabled={!rename.name.trim()}>保存</button>
            </div>
          </form>
        </Modal>
      )}
      {ask && (
        <Modal title={ask.title} close={() => setAsk(undefined)}>
          <p className="confirmDetail">{ask.detail}</p>
          <div className="actions">
            <button onClick={() => setAsk(undefined)}>取消</button>
            <button
              className="red"
              onClick={async () => {
                if (await run(ask.req)) setAsk(undefined);
              }}
            >
              {ask.title}
            </button>
          </div>
        </Modal>
      )}
      {modal && error && <DialogError message={error} />}
    </div>
  );
}
function DialogError({ message }: { message: string }) {
  useEffect(() => {
    const dialog = document.querySelector("dialog");
    const el = document.createElement("p");
    el.className = "warn";
    el.role = "alert";
    el.textContent = message;
    dialog?.appendChild(el);
    return () => el.remove();
  }, [message]);
  return null;
}
