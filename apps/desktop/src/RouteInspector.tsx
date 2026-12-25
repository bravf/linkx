import { useEffect, useRef, useState, type FormEvent } from "react";
import { invoke } from "@tauri-apps/api/core";
import { Typewriter, Switch } from "animal-island-ui";
import { ArrowDownLeft, ArrowUpRight, ArrowRight, Check, CircleHelp, Clipboard, Clock3, Copy, ExternalLink, Globe2, KeyRound, Link2, LoaderCircle, LockKeyhole, Monitor, Radio, Server, ShieldCheck, X, TriangleAlert } from "lucide-react";
import { Coast } from "./Coast";
import "./RouteInspector.css";

type Side = "host" | "guest";
type Connection = {
  id: number; phase: "preparing" | "invite" | "connecting" | "verify" | "reply" | "connected" | "ended";
  code: string; target: string; check: string; until: number; local: string;
  sent: number; received: number; active: number; note: string;
};
type Status = { revision: number; host: Connection | null; guest: Connection | null; error?: string };
type Action = { action: "state" } | { action:"start"; side: Side; ip?: string; port?: number; outside: boolean; demo?: boolean; code?:string } |
  { action: "stop"; side: Side; id: number } | { action:"approve"; side: Side; id:number; code:string };
const labels = { preparing:"正在准备", invite:"等待对方加入", connecting:"正在直连", verify:"等待核对", reply:"正在直连", connected:"已直连", ended:"已结束" };
const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)").matches;

function remaining(until:number) {
  const seconds = Math.max(0, until - Math.floor(Date.now()/1000));
  return Math.floor(seconds/60) + ":" + String(seconds%60).padStart(2, "0");
}
function volume(n:number) {
  if (n<1024) return n+" B";
  return n<1048576 ? (n/1024).toFixed(1)+" KB" : (n/1048576).toFixed(1)+" MB";
}

function CopyValue({ value, label }: { value:string; label:string }) {
  const field = useRef<HTMLInputElement>(null);
  const [copied, setCopied] = useState(false);
  const [manual, setManual] = useState(false);
  useEffect(() => { if (!copied) return; const timer=setTimeout(()=>setCopied(false),1800); return ()=>clearTimeout(timer); },[copied]);
  async function copy() {
    try { await navigator.clipboard.writeText(value); }
    catch {
      field.current?.select();
      if (!document.execCommand("copy")) { setManual(true); return; }
    }
    setManual(false);setCopied(true);
  }
  return <div><label>{label}</label><div className="copybox">
    <input aria-label={label} ref={field} readOnly value={value} onFocus={e=>e.target.select()} />
    <button className="copy" onClick={copy} aria-label={"复制"+label}>{copied?<Check size={17}/>:<Copy size={17}/>}</button>
  </div><small role="status">{copied?"已复制":manual?"已选中，请用系统快捷键复制。":""}</small></div>;
}

function Panel({ side, session: s, run, ready }:{side:Side; session:Connection|null; run:(a:Action)=>Promise<void>; ready:boolean}) {
  const host=side==="host";
  const [ip,setIp]=useState("");
  const [port,setPort]=useState("");
  const [demo,setDemo]=useState(false);
  const [code,setCode]=useState("");
  const [outside,setOutside]=useState(false);
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState("");
  const [protocol,setProtocol]=useState("http");
  const phase=s?.phase;
  useEffect(()=>{setError(""); setProtocol("http");},[s?.id]);
  useEffect(()=>{if(phase==="verify" || phase==="connected") setCode("");},[phase]);
  async function execute(fn:()=>Promise<void>){
    if (busy) return;
    setError(""); setBusy(true);
    try { await fn(); } catch(err){setError(String(err));} finally {setBusy(false);}
  }
  function submit(e:FormEvent) {
    e.preventDefault();
    const req:Action=host ? {action:"start",side,ip:demo?"":ip.trim(),port:demo?0:Number(port),demo,outside} :
      {action:"start",side,code:code.trim(),outside};
    void execute(()=>run(req));
  }
  const connected=s?.phase==="connected";
  const active=s && s.phase!=="ended";
  return <section className={"panel "+side} aria-label={host?"共享服务":"访问服务"}>
    <div className="panel-title">
      <span className="mark">{host?<ArrowUpRight/>:<ArrowDownLeft/>}</span>
      <h2>{host?"共享服务":"访问服务"}</h2>
      <span role="status" className={"status "+(phase||"idle")}><i/>{phase?labels[phase]:host?"未共享":"未连接"}</span>
    </div>
    {!active && <form onSubmit={submit}>
      <p className="hint">{host?"选择局域网里的设备和端口，分享给另一台电脑。":"输入对方发来的连接码，访问已获授权的服务。"}</p>
      {host?<div className="entry">
        {demo?<div className="demo"><Radio size={19}/>内置连接测试页，未开放局域网服务</div>:
        <div className="pair">
          <label>设备 IPv4 地址<input value={ip} placeholder="192.168.1.109" maxLength={15} required onChange={e=>setIp(e.target.value)} autoComplete="off" spellCheck={false}/></label>
          <label>TCP 端口<input type="number" value={port} required min={1} max={65535} placeholder="8080" onChange={e=>setPort(e.target.value)}/></label>
        </div>}
        <label className="demo-select"><input type="checkbox" checked={demo} onChange={e=>setDemo(e.target.checked)}/>仅共享内置测试页</label>
      </div>:<div className="entry">
        <label>连接码<div className="invite-field"><KeyRound size={17}/><input aria-label="连接码" value={code} required autoCapitalize="off" autoCorrect="off" autoComplete="off" spellCheck={false} maxLength={120} placeholder="粘贴 LX1C. 开头的连接码" onChange={e=>setCode(e.target.value)}/></div></label>
        <span className="subtle"><Clock3 size={14}/>连接码 5 分钟内有效</span>
      </div>}
      <div className="netrow"><Globe2 size={16}/>跨网络连接<Switch className="switch" checked={outside} aria-label={(host?"共享":"访问")+"跨网络连接"} onChange={setOutside}/></div>
      {outside&&<p className="notice">两端均需开启。Cloudflare STUN 可见公网 IP，不中转数据。</p>}
      {s?.note && <p className="error" role="status">{s.note}</p>}
      <button className="primary" type="submit" disabled={!ready || busy}>{busy?<LoaderCircle className="spin" size={18}/>:host?<Link2 size={19}/>:<ArrowRight size={19}/>}{host?"生成连接码":"发起访问"}</button>
    </form>}
    {active&&<div className="session">
      <div className="meta"><span>{host?s.target||"准备共享服务":connected?s.target:"等待对方确认"}</span>{s.until>0 && <span className="timer"><Clock3 size={14}/>{remaining(s.until)}</span>}</div>
      {phase==="invite"&&<>
        <CopyValue label="临时连接码" value={s.code}/>
        <p>只发给你信任的设备。对方输入后，请核对两台电脑的校验码。</p>
      </>}
      {(phase==="reply" || phase==="connecting" || phase==="preparing")&&<>
        <div className="waiting"><LoaderCircle className="spin" size={28}/>{phase==="preparing"?"准备连接信息…":"正在和另一台电脑建立直连…"}</div>
        {s.note&&<p>{s.note}</p>}
      </>}
      {phase==="verify"&&<>
        <div className="verify"><label>配对校验码</label><strong>{s.check}</strong></div>
        <p>{host?"和对方核对两端校验码。完全一致再允许共享，否则请取消。":"请把校验码读给对方，由共享方核对并批准。若不一致请取消。"}</p>
        {host&&<button disabled={busy} className="primary" onClick={()=>execute(()=>run({action:"approve",side,id:s.id,code:s.check}))}><ShieldCheck size={18}/>一致，允许共享</button>}
      </>}
      {connected&&<>
        {host?<div className="approved"><ShieldCheck size={27}/><div><b>已授权访问</b><p>仅共享上方服务，可随时停止。</p></div></div>:<>
          <CopyValue label="本机访问地址" value={s.local}/>
          <div className="open-row">
            {s.target!=="LinkX 内置测试页" && <select aria-label="访问协议" value={protocol} onChange={e=>setProtocol(e.target.value)}><option value="http">HTTP</option><option value="https">HTTPS</option><option value="ssh">SSH</option><option value="tcp">其他 TCP</option></select>}
            {(protocol==="http"||protocol==="https")&&<button className="secondary" onClick={()=>execute(()=>invoke<void>("open_service",{id:s.id,https:protocol==="https"}))}><ExternalLink size={16}/>在浏览器打开服务</button>}
          </div>
          {protocol==="https"&&<p>本地地址可能与证书不符，请勿忽略证书警告。</p>}
          {protocol==="ssh"&&<code>ssh -p {s.local.split(":")[1]} 用户名@127.0.0.1</code>}
          {protocol==="tcp"&&<p>将本机访问地址填入对应的客户端。</p>}
        </>}
        <div className="stats"><span>{s.active} 条 TCP 流</span><span>↑ {volume(s.sent)}</span><span>↓ {volume(s.received)}</span></div>
        {s.note&&<p role="status" className="error">{s.note}</p>}
      </>}
      <button type="button" className="stop" disabled={busy} onClick={()=>execute(()=>run({action:"stop",side,id:s.id}))}>
        {connected?host?"停止共享":"断开访问":phase==="verify"&&host?"拒绝并取消":"取消连接"}
      </button>
    </div>}
    {error&&<p role="alert" className="error">{error}</p>}
  </section>;
}

export default function App(){
  const [state,setState]=useState<Status>({revision:0,guest:null,host:null});
  const [failure,setFailure]=useState("");
  const help=useRef<HTMLDialogElement>(null);
  async function run(request:Action){
    const value=await invoke<Status>("direct",{request});
    setState(prev=>value.revision>prev.revision?value:prev);
    if(value.error)throw new Error(value.error);
  }
  useEffect(()=>{
    let alive=true, timer=0;
    async function refresh(){
      try { await run({action:"state"}); if(alive)setFailure(""); }
      catch {if(alive)setFailure("暂时无法读取连接状态，正在重试。");}
      if(alive)timer=window.setTimeout(refresh,700);
    }
    void refresh();
    return ()=>{alive=false;window.clearTimeout(timer);};
  },[]);
  const count=[state.host,state.guest].filter(s=>s?.phase==="connected").length;
  return <main>
    <header>
      <div className="brand"><span><Link2 size={27} strokeWidth={2.9}/></span>LinkX</div>
      <div className="tools"><span><Monitor size={16}/>本机 · {count?count+" 项直连":"暂无连接"}</span><button onClick={()=>help.current?.showModal()}><CircleHelp size={17}/>使用帮助</button></div>
    </header>
    <section className="banner">
      <Coast active={count>0}/>
      <div className="title"><h1>设备直连</h1><p><Typewriter speed={38} autoPlay={!reduceMotion}>这台电脑可以同时访问和共享服务。</Typewriter></p></div>
    </section>
    {failure&&<div role="alert" className="error"><TriangleAlert size={16}/>{failure}</div>}
    <div className="panels">{(["guest","host"] as const).map(side=><Panel key={side} side={side} session={state[side]} run={run} ready={state.revision>0&&!failure}/>)}</div>
    <footer><span><LockKeyhole size={15}/>两端加密直连，云端仅协助配对</span><span>关闭窗口将断开连接</span></footer>
    <dialog ref={help} aria-labelledby="help-title" onClick={e=>{if(e.target===help.current)help.current.close();}}>
      <div className="help-content">
        <div className="panel-title"><h2 id="help-title">如何连接两台电脑</h2><button aria-label="关闭帮助" onClick={()=>help.current?.close()}><X size={20}/></button></div>
        <h3><Server size={18}/>在提供服务的电脑上</h3>
        <p>填写同一局域网内另一台设备的私有 IPv4 和 TCP 端口，或勾选内置测试页。点“生成连接码”，通过可信渠道发给对方。</p>
        <h3><Clipboard size={18}/>在需要访问的电脑上</h3>
        <p>粘贴连接码，点“发起访问”。若两台电脑不在同一网络，请在生成和输入连接码前都开启“跨网络连接”。部分网络可能阻止直连。</p>
        <h3><ShieldCheck size={18}/>核对并授权</h3>
        <p>当面或通话核对校验码，确认一致后由共享方批准。访问方可复制本机入口，或手动打开网页服务。每次授权最长 30 分钟，两个方向可独立停止。</p>
        <p className="fine">LinkX 0.2.0 · 配对信息可能包含局域网和公网 IP，发现服务最多保留 5 分钟。仅转发指定 TCP 服务，不修改系统路由。</p>
      </div>
    </dialog>
  </main>;
}
