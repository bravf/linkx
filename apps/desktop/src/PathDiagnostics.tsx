import { useState } from "react";
import { Copy, Check } from "lucide-react";

type PerformanceReport = {
  directBytes: number; relayBytes: number; compressedFrames: number;
  failedOpens: number; switches: number; openCount: number;
  peerWaitMS?: number; gatherMS?: number; signalMS: number; iceMS: number; relaySetupMS: number;
  engineMS: number; connectMS: number; verifyMS: number;
  openMS: number; resolveMS: number; dialMS: number; firstMS: number;
};
export type PathReport = {
  performance?: PerformanceReport;
  startup?: { coordinatorMS?: number; natMS?: number; udpMS?: number; fallbackMS?: number;
    tcpMS?: number; pathMS?: number; origin?: number };
  want?: number;
  lanes?: number;
  relayLanes?: number;
  onlineMS?: number;
  directMS?: number;
  activeDirect?: number;
  activeRelay?: number;
  mapped: boolean;
  ipv6: boolean;
  udp: string;
  tcp: string;
  stage: string;
  coordinator: string;
  join?: string;
  attempts: number;
  seconds: number;
  restarts: number;
  code: number;
};

const nat: Record<string, string> = {
  OpenInternet: "开放网络", NoPAT: "端口保持", FullCone: "全锥型",
  Restricted: "受限锥型", PortRestricted: "端口受限锥型",
  Symmetric: "对称型", SymUdpFirewall: "对称型 UDP 防火墙",
  SymmetricEasyInc: "对称型 · 端口递增", SymmetricEasyDec: "对称型 · 端口递减",
};
const stages: Record<string, string> = {
  ice: "已直连", recheck: "复查直连", relay: "已中继", starting: "准备直连", stream: "等待直连通道",
  identity: "校验身份", ping: "验证往返", standby: "建立备用通道",
  direct: "已直连", retry: "等待重试", unavailable: "直连不可用",
};
const coordination: Record<string, string> = {
  waiting: "等待接入", connected: "已接入", both: "双方已接入", unavailable: "无法读取",
};
const joinSteps: Record<string, string> = {
  local: "本机端点未接入", bridge: "等待协调通道", peer: "等待对端注册",
};
const failures = [
  "暂无", "操作取消", "等待通道超时", "实例未就绪", "通道已关闭", "尚无虚拟网络路由",
  "路径未就绪", "不支持此地址类型", "地址已占用", "连接被拒绝", "网络已变化",
  "资源不足", "通道读写错误", "缓冲区不足",
];
const isSymmetric = (value: string) => value.startsWith("Symmetric") || value === "SymUdpFirewall";
const hard = (value: string) => value === "Symmetric" || value === "SymUdpFirewall";

function explain(a: PathReport, b: PathReport | undefined, relay: boolean) {
  if (!relay) return "";
  if (a.stage === "unavailable" || b?.stage === "unavailable")
    return "有一台设备未启用直连组件，请检查两端安装包及版本。";
  if (a.stage === "recheck") return "直连响应较慢，新连接暂用中继。";
  if (a.stage === "retry" || b?.stage === "retry")
    return "直连组件正在等待重试，现有中继仍可使用。";
  if (a.stage !== "stream") return "";
  if (a.seconds < 15) return "中继已可用，正在后台尝试直连。";
  if (a.join === "local" || b?.join === "local")
    return (a.join === "local" ? "本机" : "对端") + "的直连组件尚未接入协调节点。若持续未接入，LinkX 会自动重试，中继可以继续使用。";
  if (a.join === "bridge" || b?.join === "bridge")
    return "正在通过加密连接建立协调通道。若仍未就绪，LinkX 会自动重试。";
  if (a.join === "peer" || b?.join === "peer")
    return "协调节点只收到了一个端点的注册，正在等待另一个端点接入。中继可以继续使用。";
  if (a.coordinator === "waiting" || b?.coordinator === "waiting")
    return "协调连接尚未就绪，暂时无法判断两端能否打洞。";
  if (b && isSymmetric(a.udp) && isSymmetric(b.udp) && (hard(a.udp) || hard(b.udp))) {
    const udp = "双方均为对称型映射，当前网络组合不支持 UDP 打洞。";
    if (!a.tcp || !b.tcp) return udp + "TCP 映射信息不足，暂用中继。";
    if (a.tcp.startsWith("Symmetric") && b.tcp.startsWith("Symmetric"))
      return udp + "双方 TCP 映射也都是对称型，当前无法发起 TCP 打洞。中继可以继续使用。";
    return udp + "LinkX 会继续尝试其他直连路径。";
  }
  if ((!a.mapped && !a.udp) || (b && !b.mapped && !b.udp))
    return "有设备未获得 UDP 映射结果。可能是 STUN 未响应或网络受限，尚不能确定防火墙是否拦截。";
  if (a.coordinator === "both" || b?.coordinator === "both")
    return "双方已接入协调节点，但直连通道尚未建立。LinkX 会保留中继并继续尝试。";
  return "还在等待直连通道。单凭超时无法确定是网络限制还是客户端问题。";
}

function elapsed(ms?: number) {
  if (ms == null || ms <= 0) return "—";
  return ms < 1000 ? ms + " ms" : (ms / 1000).toFixed(1) + " 秒";
}

function volume(n?: number) {
  if (n == null) return "—";
  if (n < 1024) return n + " B";
  return n < 1048576 ? (n / 1024).toFixed(1) + " KiB" : (n / 1048576).toFixed(2) + " MiB";
}

function performanceRows(p?: PerformanceReport, s?: PathReport["startup"], showStartup = false) {
  return [
    ["信令与等待", elapsed(p?.signalMS)],
    ["其中等待对端", elapsed(p?.peerWaitMS)],
    ["其中收集地址", elapsed(p?.gatherMS)],
    ["首轮直连", elapsed(p?.iceMS)],
    ["建立中继", elapsed(p?.relaySetupMS)],
    ["准备直连", elapsed(p?.engineMS)],
    ...(showStartup ? [
      ["本端接入协调节点", elapsed(s?.coordinatorMS)],
      ["识别 UDP 网络", elapsed(s?.natMS)],
      ["首次 UDP 调度", elapsed(s?.udpMS)],
      ["UDP 后续协商", elapsed(s?.fallbackMS)],
      ["首次 TCP 调度", elapsed(s?.tcpMS)],
      ["底层路径接入", elapsed(s?.pathMS)],
      ["首条接入路径", ["—", "UDP", "TCP", "地址直连"][s?.origin ?? 0] ?? "—"],
    ] : []),
    ["建立通道", elapsed(p?.connectMS)],
    ["身份与往返验证", elapsed(p?.verifyMS)],
    ["业务通道等待", elapsed(p?.openMS)],
    ["共享目标检查", elapsed(p?.resolveMS)],
    ["连接目标", elapsed(p?.dialMS)],
    ["首字节", elapsed(p?.firstMS)],
    ["开流尝试", String(p?.openCount ?? "—")],
    ["连接失败", String(p?.failedOpens ?? "—")],
    ["路径切换", String(p?.switches ?? "—")],
    ["压缩帧数", String(p?.compressedFrames ?? "—")],
  ];
}

function entries(d: PathReport, showLanes: boolean) {
  const skip = d.stage === "ice" || d.stage === "unavailable";
  const pending = skip ? "未检测" : d.seconds < 15 && d.stage !== "direct" ? "检测中" : "未判定";
  const progress = d.stage === "stream" ? " · " + d.seconds + " 秒" : "";
  return [
    ["当前阶段", (stages[d.stage] || "等待更新") + progress],
    ["首次可用", elapsed(d.onlineMS)],
    ["首次直连", elapsed(d.directMS)],
    ["可用到直连", d.onlineMS && d.directMS && d.directMS >= d.onlineMS
      ? d.directMS === d.onlineMS ? "立即" : elapsed(d.directMS - d.onlineMS)
      : "—"],
    ["活动连接", d.activeDirect == null ? "—" : `直连 ${d.activeDirect} · 中继 ${d.activeRelay ?? 0}`],
    ["直连流量", volume(d.performance?.directBytes)],
    ["中继流量", volume(d.performance?.relayBytes)],
    ["中继数据通道", d.relayLanes == null ? "—" : d.relayLanes + "/2 就绪"],
    ...(showLanes ? [["并行通道", d.lanes == null ? "—" : d.lanes + (d.want ? " 条 · 按需调整" : "/6 就绪")]] : []),
    ["UDP 映射", d.mapped || d.udp ? "已收到 STUN 响应" : "未观察到映射"],
    ["UDP NAT", nat[d.udp] || pending],
    ["TCP NAT", nat[d.tcp] || pending],
    ["IPv6 候选", d.ipv6 ? "有公网地址" : "未发现公网地址"],
    ["协调节点", skip ? "未使用" : joinSteps[d.join || ""] || coordination[d.coordinator] || "等待结果"],
    ["通道尝试", skip ? "—" : d.attempts + " 次" + (d.restarts ? " · 重建 " + d.restarts + " 次" : "")],
    ["通道反馈", skip ? "—" : d.code && d.stage !== "direct" ? failures[d.code] + " (" + d.code + ")" : "暂无异常"],
  ];
}

export function PathDiagnostics({ local, remote, supported, relay, summary }: {
  local: PathReport; remote?: PathReport; supported?: boolean; relay: boolean; summary: string;
}) {
  const [copied, setCopied] = useState("");
  const hint = explain(local, remote, relay);
  const showLanes = local.lanes != null || remote?.lanes != null;
  const left = entries(local, showLanes);
  const right = remote && entries(remote, showLanes);
  const missing = supported ? "等待对端报告" : "对端升级至 0.15.0 后可查看双方数据";
  const showStartup = !!(local.startup || remote?.startup);
  const stats = performanceRows(local.performance, local.startup, showStartup);
  const otherStats = performanceRows(remote?.performance, remote?.startup, showStartup);
  const showStats = local.performance || remote?.performance;
  const report = [
    summary, hint, "检测项 / 本机 / 对端",
    ...left.map(([title, value], i) => [title, value, right?.[i][1] || "—"].join(" / ")),
    ...(showStats ? stats.map(([title, value], i) => [title, value, otherStats[i][1]].join(" / ")) : []),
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
      {showStartup && <p>从“本端接入协调节点”到“底层路径接入”均为本轮直连组件启动后的时间点，各项可同时进行，无需相加。横线表示未观察到该步骤。</p>}
      <p>其他耗时为本次连接的平均值。首字节按新建 TCP 连接统计，包含应用等待时间。流量按压缩后双向业务数据计算。</p>
      <table aria-label="传输详情">
        <thead><tr><th>检测项</th><th>本机</th><th>对端</th></tr></thead>
        <tbody>{stats.map(([key, value], i) => <tr key={key}>
          <th scope="row">{key}</th><td>{value}</td><td>{otherStats[i][1]}</td>
        </tr>)}</tbody>
      </table>
    </details>}
    <div className="pathFoot">
      <span>两端各自计时，首次可用包含等待对端的时间。切换后，已有连接沿用原路径。</span>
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
