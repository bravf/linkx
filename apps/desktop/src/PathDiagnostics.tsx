import { useState } from "react";
import { Copy, Check } from "lucide-react";

type Trace = {
  protocol?: "quic" | "tcp";
  directMS?: number;
  history?: { ms: number; udp: string; tcp: string }[];
  events: [number, number][];
};
type PerformanceReport = {
  networks?: number; recovered?: number; probeMiss?: number; busy?: number;
  targetErrors?: number; denied?: number; openFailures?: number; labelFailures?: number;
  responseFailures?: number; unreachable?: number;
  incomingBytes?: number[];
  outgoingBytes?: number[];
  udpDrops?: number;
  compressedFrames: number;
  failedOpens: number; switches: number; openCount: number;
  signalMS: number;
  quicSetupMS?: number; quicFallbacks?: number;
  engineMS: number; connectMS: number; verifyMS: number;
  openMS: number; resolveMS: number; dialMS: number; firstMS: number;
};
export type PathReport = {
  drops?: number; lastDrop?: "closed" | "timeout" | "io";
  inbound?: Trace;
  outbound?: Trace;
  frozen?: boolean;
  activeDirect?: number;
  activeRelay?: number;
  activeUnknown?: number;
  performance?: PerformanceReport;
  startup?: { coordinatorMS?: number; natMS?: number; udpMS?: number; fallbackMS?: number;
    tcpMS?: number; pathMS?: number; origin?: number };
  onlineMS?: number;
  directMS?: number;
  udp: string;
  tcp: string;
  stage: string;
  coordinator: string;
  attempts: number;
  code: number;
};

const nat: Record<string, string> = {
  OpenInternet: "开放网络", NoPAT: "端口保持", FullCone: "全锥型",
  Restricted: "受限锥型", PortRestricted: "端口受限锥型",
  Symmetric: "对称型", SymUdpFirewall: "对称型 UDP 防火墙",
  SymmetricEasyInc: "对称型 · 端口递增", SymmetricEasyDec: "对称型 · 端口递减",
};
const stages: Record<string, string> = {
  idle: "等待访问", joining: "建立服务通道", mixed: "直连和中继", unknown: "路径待确认",
  relay: "已中继", direct: "已直连",
};
const failures = [
  "暂无", "操作取消", "等待通道超时", "实例未就绪", "通道已关闭", "尚无虚拟网络路由",
  "路径未就绪", "不支持此地址类型", "地址已占用", "连接被拒绝", "网络已变化",
  "资源不足", "通道读写错误", "缓冲区不足",
];
function elapsed(ms?: number) {
  if (ms == null || ms <= 0) return "—";
  return ms < 1000 ? ms + " ms" : (ms / 1000).toFixed(1) + " 秒";
}

const events = [
  "TCP 调度", "TCP 任务结束", "TCP 任务取消", "TCP 尝试", "本地端口选择失败",
  "TCP 映射失败", "TCP 映射成功", "地址交换失败", "收到交换响应", "收到对端请求",
  "响应端连接成功", "响应端连接失败", "监听失败", "开始监听", "接收超时", "接收失败",
  "TCP 未判定跳过", "TCP 对称型跳过", "UDP 锥型互连", "UDP 对称与锥型",
  "UDP 递增或递减型互连", "UDP 任务结束", "UDP 任务取消", "UDP 接入失败",
  "UDP 未取得套接字", "UDP 尝试异常", "UDP 无候选", "UDP 接入成功",
  "TCP 主动连接成功", "TCP 主动连接未成功", "TCP 监听接入成功",
  "TCP 任务因暂时排除对端而结束", "TCP 等待对端类型",
];
function traceLines(d?: PathReport) {
  if (!d) return [];
  return ([["本机访问", d.outbound], ["对方访问", d.inbound]] as const).flatMap(([title, t]) => {
    if (!t) return [];
    const types = (t.history ?? []).map(v =>
      (v.ms ? elapsed(v.ms) : "启动时") + " · UDP " + (nat[v.udp] || "未判定") + " · TCP " + (nat[v.tcp] || "未判定"));
    const counts = events.flatMap((label, i) => {
      const value = t.events?.[i];
      return value?.[0] ? [label + " " + value[0] + " 次，最近 " + elapsed(value[1])] : [];
    });
    return [title, "本轮建网到直连 " + elapsed(t.directMS), ...types, ...counts];
  });
}

function performanceRows(p?: PerformanceReport, s?: PathReport["startup"], showStartup = false) {
  return [
    ["建立同步连接（含等待对端）", elapsed(p?.signalMS)],
    ["准备独立网络", elapsed(p?.engineMS)],
    ...(showStartup ? [
      ["本端接入协调节点", elapsed(s?.coordinatorMS)],
      ["识别 UDP 网络", elapsed(s?.natMS)],
      ["首次 UDP 调度", elapsed(s?.udpMS)],
      ["UDP 后续协商", elapsed(s?.fallbackMS)],
      ["首次 TCP 调度", elapsed(s?.tcpMS)],
      ["底层路径接入", elapsed(s?.pathMS)],
      ["首条接入路径", ["—", "UDP", "TCP", "地址直连"][s?.origin ?? 0] ?? "—"],
    ] : []),
    ["QUIC 协商与认证", elapsed(p?.quicSetupMS)],
    ["QUIC 回退到加密 TCP", p?.quicFallbacks == null ? "—" : p.quicFallbacks + " 次"],
    ["虚拟 TCP 建连", elapsed(p?.connectMS)],
    ["TCP 身份与往返验证", elapsed(p?.verifyMS)],
    ["业务通道等待", elapsed(p?.openMS)],
    ["共享目标检查", elapsed(p?.resolveMS)],
    ["连接目标", elapsed(p?.dialMS)],
    ["首字节", elapsed(p?.firstMS)],
    ["开流尝试", String(p?.openCount ?? "—")],
    ["开流失败", String(p?.failedOpens ?? "—")],
    ["等待通道失败", String(p?.openFailures ?? "—")],
    ["发送访问请求失败", String(p?.labelFailures ?? "—")],
    ["应答中断或超时", String(p?.responseFailures ?? "—")],
    ["共享端报告未接通", String(p?.unreachable ?? "—")],
    ["本端授权或目标检查失败", String(p?.denied ?? "—")],
    ["本端连接目标失败", String(p?.targetErrors ?? "—")],
    ["本端并发或频率受限", String(p?.busy ?? "—")],
    ["独立网络启动次数", String(p?.networks ?? "—")],
    ["心跳超时复核次数", String(p?.probeMiss ?? "—")],
    ["原网络恢复成功次数", String(p?.recovered ?? "—")],
    ["路径切换", String(p?.switches ?? "—")],
    ["压缩帧数", String(p?.compressedFrames ?? "—")],
    ["我访问对方（B）", p?.outgoingBytes?.join(" · ") ?? "—"],
    ["对方访问我（B）", p?.incomingBytes?.join(" · ") ?? "—"],
    ["本端 UDP 丢弃", String(p?.udpDrops ?? "—")],
  ];
}

function businessProtocol(d: PathReport) {
  const name = (p?: Trace["protocol"]) => p === "quic" ? "QUIC" : p === "tcp" ? "加密 TCP" : "";
  const out = name(d.outbound?.protocol), incoming = name(d.inbound?.protocol);
  if (out && incoming && out !== incoming) return `访问 ${out} · 共享 ${incoming}`;
  return out || incoming || "—";
}

function diagnosticRows(d: PathReport) {
  const active = d.stage !== "idle" && d.stage !== "joining";
  return [
    ["当前阶段", stages[d.stage] || "等待更新"],
    ["业务传输", businessProtocol(d)],
    ["业务通道中断", d.drops == null ? "—" : d.drops + " 次"],
    ["最近中断原因", d.lastDrop ? ({closed:"业务会话关闭", timeout:"心跳复核失败", io:"心跳连接中断"}[d.lastDrop] || "—") : "—"],
    ["授权同步就绪", elapsed(d.onlineMS)],
    ["首次观察到直连", elapsed(d.directMS)],
    ["UDP NAT", active ? nat[d.udp] || "未判定" : "—"],
    ["TCP NAT", active ? nat[d.tcp] || "未判定" : "—"],
    ["虚拟 TCP 拨号", active && d.attempts != null ? d.attempts + " 次" : "—"],
    ["虚拟 TCP 反馈", !active || !d.attempts ? "—" : d.code ? failures[d.code] || "未判定" : "暂无异常"],
  ];
}

export function PathDiagnostics({ local, remote, summary }: {
  local: PathReport; remote?: PathReport; summary: string;
}) {
  const [copied, setCopied] = useState("");
  const hint = local.frozen ? "授权同步中断，已暂停新访问。恢复后将重新核对授权。"
      : local.stage === "idle" ? "设备在线。访问已授权服务时会自动建立通道。"
      : local.stage === "joining" ? "正在建立独立通道，完成后会继续本次访问。"
      : "服务路径由网络组件自动选择。直连只表示传输路径，服务响应请看首字节和开流失败记录。";
  const left = diagnosticRows(local);
  const right = remote && diagnosticRows(remote);
  const missing = "等待对端报告";
  const showStartup = !!(local.startup || remote?.startup);
  const timingRows = (d?: PathReport) => performanceRows(d?.performance, d?.startup, showStartup);
  const stats = timingRows(local);
  const otherStats = timingRows(remote);
  const showStats = local.performance || remote?.performance;
  const traces = [traceLines(local), traceLines(remote)].flatMap((lines, i) =>
    lines.length ? [i ? "对端观测" : "本机观测", ...lines] : []);
  const order = "各方向字节按直连、中继、未知排列，按最近观测到的路径统计。";
  const report = [
    summary, hint, "检测项 / 本机 / 对端",
    ...left.map(([title, value], i) => [title, value, right?.[i][1] || "—"].join(" / ")),
    ...(showStats ? stats.map(([title, value], i) => [title, value, otherStats[i][1]].join(" / ")) : []),
    showStats && order,
    ...traces,
    !right && missing,
  ].filter(Boolean).join("\n");
  return <div className="pathCompare">
    {hint && <p className="pathHint">{hint}</p>}
    <table aria-label="双方网络诊断">
      <thead><tr><th scope="col">检测项</th><th scope="col">本机</th><th scope="col">对端</th></tr></thead>
      <tbody>{left.map(([title, value], i) =>
        <tr key={title}><th scope="row">{title}</th><td>{value}</td>
          {right ? <td>{right[i][1]}</td> : i === 0 && <td rowSpan={left.length}>{missing}</td>}
        </tr>)}</tbody>
    </table>
    {showStats && <details className="pathStats">
      <summary>传输详情</summary>
      <p>{order}</p>
      {showStartup && <p>从“本端接入协调节点”到“底层路径接入”均为本轮直连组件启动后的时间点，各项可同时进行，无需相加。横线表示未观察到该步骤。</p>}
      <p>开流失败按访问端统计。共享端的目标检查、拨号失败和限流单独记录，双方数字可能对应同一请求。双向同时访问时，上方网络类型和启动时间优先显示本机访问方向。</p>
      <p>其他耗时为本次连接的平均值。首字节按新建 TCP 连接统计，包含应用等待时间。</p>
      <table aria-label="传输详情">
        <thead><tr><th>检测项</th><th>本机</th><th>对端</th></tr></thead>
        <tbody>{stats.map(([key, value], i) => <tr key={key}>
          <th scope="row">{key}</th><td>{value}</td><td>{otherStats[i][1]}</td>
        </tr>)}</tbody>
      </table>
    </details>}
    {traces.length > 0 && <details className="pathStats">
      <summary>直连协商记录</summary>
      <p>每个方向按各自设备的视角显示，时间从该方向建立网络时起算。仅保留最近八次网络类型变化。</p>
      {traces.map((line, i) => <p key={i}>{line}</p>)}
    </details>}
    <div className="pathFoot">
      <span>从本轮上线开始计时，首次观察到直连包含等待访问的时间。</span>
      <button className="text" onClick={async () => {
        try {
          await navigator.clipboard.writeText(report);
          setCopied("已复制");
        } catch { setCopied("复制失败"); }
        setTimeout(() => setCopied(""), 2000);
      }}>{copied === "已复制" ? <Check /> : <Copy />}{copied || "复制诊断"}</button>
    </div>
  </div>;
}
