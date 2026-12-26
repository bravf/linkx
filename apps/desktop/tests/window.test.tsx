// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { invoke } from "@tauri-apps/api/core";
vi.mock("@tauri-apps/api/core", () => ({ invoke: vi.fn() }));
vi.stubGlobal("matchMedia", () => ({ matches: true }));
vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
const { default: App } = await import("../src/App");
let root: Root;
const ipc = vi.mocked(invoke);
const $ = <T extends HTMLElement = HTMLElement>(selector: string) => {
  const el = document.querySelector<T>(selector);
  if (!el) throw new Error("Missing element " + selector);
  return el;
};
const click = async (selector: string) =>
  act(async () => {
    $(selector).click();
  });
const input = async (selector: string, value: string) =>
  act(async () => {
    const el = $<HTMLInputElement>(selector);
    Object.getOwnPropertyDescriptor(
      Object.getPrototypeOf(el),
      "value",
    )!.set!.call(el, value);
    el.dispatchEvent(
      new Event(el.tagName === "SELECT" ? "change" : "input", {
        bubbles: true,
      }),
    );
  });
const pick = async (label: string, option: string) => {
  await click(`[role=combobox][aria-label="${label}"]`);
  const row = Array.from(document.querySelectorAll<HTMLElement>('[role="option"]'))
    .find(el => el.textContent?.includes(option));
  expect(row).toBeDefined();
  await act(async () => row!.click());
};
const self = {
  number: "382619472",
  id: "this",
  name: "公司 Mac",
  paused: false,
};
const resource = {
  id: "res",
  name: "看板",
  ip: "192.168.1.109",
  port: 8080,
  route: "off",
};
const peer = {
  id: "win",
  name: "家庭 Windows",
  paused: false,
  status: "online",
  services: [resource],
  sent: 0,
  received: 0,
  latency: 12,
  transport: "direct",
};
const state = {
  stamp: "v1",
  access: { phase: "off", note: "", count: 0 },
  self,
  peers: [peer],
  rules: [],
  requests: [],
  revision: 1,
  logs: [],
};
const mount = async (data: unknown = state) => {
  ipc.mockResolvedValueOnce(data);
  await act(async () => root.render(<App />));
};
beforeEach(() => {
  localStorage.clear();
  ipc.mockReset();
  ipc.mockResolvedValue(false);
  vi.useFakeTimers();
  document.body.innerHTML = '<div id="root"></div>';
  root = createRoot($("#root"));
});
afterEach(async () => {
  await act(async () => root.unmount());
  vi.useRealTimers();
});
it("separates device pairing from access and sharing", async () => {
  await mount({ ...state, peers: [] });
  expect(ipc.mock.calls).toEqual([
    ["direct", { request: { action: "state" } }],
  ]);
  expect(document.querySelectorAll("nav button").length).toBe(3);
  expect($("h1").textContent).toBe("我的设备");
  expect(document.querySelector("form")).toBeNull();

  expect($<HTMLInputElement>(".numberLine input").value).toBe("382 619 472");
  await click("header button");
  expect(ipc).toHaveBeenCalledTimes(1);
  expect(document.querySelectorAll("dialog input")).toHaveLength(2);
  await input('dialog input[aria-label="对方的设备 ID"]', "382 619 472");
  expect($<HTMLButtonElement>("dialog .primary").disabled).toBe(true);
  await input('dialog input[aria-label="对方的设备 ID"]', "715 392 846");
  await input('dialog input[aria-label="验证消息"]', "🌈".repeat(51));
  expect($(".count").textContent).toBe("50/50");
  await input('dialog input[aria-label="验证消息"]', "家里的电脑");
  ipc.mockResolvedValueOnce({
    ...state,
    revision: 2,
    requests: [
      {
        id: "r",
        number: "715392846",
        message: "家里的电脑",
        created: 1000,
        outgoing: true,
      },
    ],
  });
  await click("dialog .primary");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "request", id: "715392846", message: "家里的电脑" },
  });
  expect(document.querySelector("dialog")).toBeNull();
  expect($(".requests").textContent).toContain("等待对方同意");
  expect($(".requests").textContent).toContain("家里的电脑");
  await click(".request button");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "withdraw", id: "r" },
  });
});
const field = "[aria-label=共享地址]",
  recipient = ".recipient input";
const shared = { ...resource, peers: ["win"], enabled: true, available: true };
const openShares = async (rules: unknown[] = []) => {
  await mount({ ...state, rules });
  await click("nav button:nth-child(2)");
};
const addShare = async () => {
  await openShares();
  await click("header button");
};
const confirmShare = async (obj: object) => {
  await click(recipient);
  await click("form .primary");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: {
      action: "batch",
      stamp: "v1",
      items: [
        expect.objectContaining({ peers: ["win"], draft: false, ...obj }),
      ],
    },
  });
};
it("requires a recipient and allows pausing a saved share", async () => {
  await addShare();
  await input(field, "192.168.1.109:8080");
  await input("[aria-label=共享名称]", "图表");
  expect($<HTMLButtonElement>("form .primary").disabled).toBe(true);
  ipc.mockResolvedValueOnce({ ...state, revision: 2, rules: [shared] });
  await confirmShare({
    name: "图表",
    kind: "service",
    ip: "192.168.1.109",
    port: 8080,
    id: "",
    protocol: "",
  });
  expect($(".share").textContent).toContain("家庭 Windows");
  await click(".share [role=switch]");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "toggle", id: "res", enabled: false },
  });
});
it("enables native routing, then opens the original IP using the default browser", async () => {
  await mount();
  await click("nav button:first-child");
  expect(document.querySelector(".service .actions button")).toBeNull();
  ipc.mockResolvedValueOnce(true);
  ipc.mockResolvedValueOnce({
    ...state,
    access: { phase: "ready", count: 1, note: "" },
    revision: 2,
    peers: [{ ...peer, services: [{ ...resource, route: "ready" }] }],
  });
  await click("nav button:last-child");
  await click(".network [role=switch]");
  await click("nav button:first-child");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "network", enabled: true },
  });
  await click("button.identity");
  expect($(".service").textContent).toContain("192.168.1.109:8080");
  expect($(".service").textContent).not.toContain("127.0.0.1");
  ipc.mockResolvedValueOnce(undefined);
  await click(".service .actions button");
  expect(ipc).toHaveBeenLastCalledWith("open_service", {
    peer: "win",
    id: "res",
    https: false,
  });
});
it("keeps receiving and sharing independent", async () => {
  await mount();
  await click("nav button:first-child");
  ipc.mockResolvedValueOnce({ ...state, revision: 2 });
  await click(".settingsButton");
  await click(".receive [role=switch]");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "receive", id: "win", enabled: false },
  });
});
it("keeps invalid edits in the dialog", async () => {
  await addShare();
  await input(field, "127.0.0.1:80");
  await click(recipient);
  ipc.mockResolvedValueOnce({ ...state, error: "无效地址" });
  await click("form .primary");
  expect($("dialog [role=alert]").textContent).toBe("无效地址");
});
it("remembers the order of overlapping endpoints", async () => {
  await mount({
    ...state,
    peers: [peer, { ...peer, id: "second", name: "另一台" }],
  });
  await click("nav button:first-child");
  ipc.mockResolvedValueOnce({ ...state, revision: 2 });
  await click('[aria-label="下移家庭 Windows"]');
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "order", peers: ["this", "second", "win"] },
  });
});
it.each(["Windows", "Mac"])(
  "keeps outgoing shares active when %s stops system access",
  async (platform) => {
    const other = platform === "Windows" ? "Mac" : "Windows";
    const both = {
      ...state,
      self: { ...self, name: platform },
      peers: [
        { ...peer, name: other, services: [{ ...resource, route: "ready" }] },
      ],
      rules: [
        {
          id: "local1",
          name: "本地服务",
          ip: "10.23.1.4",
          port: 443,
          peers: [peer.id],
          enabled: true,
          available: true,
        },
      ],
      access: { phase: "ready", count: 1, note: "" },
    };
    await mount(both);
    expect($("header").textContent).toContain("已接入 1 项服务");
    await click("nav button:first-child");
    await click("button.identity");
    expect($(".service").textContent).toContain("已接入");
    expect(document.body.textContent).not.toContain("共享给对方");
    await click(".settingsButton");
    expect($(".options").textContent).toContain("共享给对方 1 项");
    ipc.mockResolvedValueOnce(true);
    ipc.mockResolvedValueOnce({
      ...both,
      access: state.access,
      peers: [{ ...peer, name: other }],
      revision: 2,
    });
    await click("nav button:last-child");
    await click(".network [role=switch]");
    await click("nav button:first-child");
    expect(ipc).toHaveBeenLastCalledWith("direct", {
      request: { action: "network", enabled: false },
    });
    expect($(".service").textContent).toContain("远程访问已关闭");
    await click("nav button:nth-child(2)");
    expect($(".device").textContent).toContain("共享中");
    expect($(".device").textContent).toContain(other);
    expect(ipc).toHaveBeenCalledTimes(3);
  },
);
it("previews canonical subnets, validates each edit and clears selections", async () => {
  await addShare();
  await input(field, "192.168.0.*");
  expect($(".scopePreview").textContent).toContain("192.168.0.255");
  expect($(".scopePreview").textContent).toContain("全部 TCP + UDP 端口");
  await click(recipient);
  for (const bad of [
    "10.*.9.*",
    "0.0.0.0/0",
    "192.168.1.55/24",
    "8.8.8.*",
    "172.*.*.*",
  ]) {
    await input(field, bad);
    expect($<HTMLButtonElement>("form .primary").disabled).toBe(true);
    expect($("form [role=alert]")).toBeTruthy();
  }
  await input(field, "192.168.0.*");
  expect($<HTMLInputElement>(recipient).checked).toBe(false);
  await confirmShare({
    kind: "subnet",
    ip: "192.168.0.0/24",
    port: 0,
    protocol: "both",
    ping: false,
  });
});
it("stores an inactive host draft before pairing", async () => {
  await mount({ ...state, peers: [] });
  await click("nav button:nth-child(2)");
  await click("header button");
  await input(field, "10.3.4.5");
  expect($<HTMLButtonElement>("form .primary").textContent).toBe("保存草稿");
  const draft = { name: "备用主机", port: 0, ip: "10.3.4.5", peers: [] };
  await input("[aria-label=共享名称]", draft.name);
  ipc.mockResolvedValueOnce({
    ...state,
    peers: [],
    revision: 2,
    rules: [{ ...draft, id: "draft", enabled: false, available: false }],
  });
  await click(".shareEditor .draftOnly");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: {
      action: "batch",
      stamp: "v1",
      items: [
        expect.objectContaining({
          ...draft,
          id: "",
          kind: "host",
          draft: true,
        }),
      ],
    },
  });
  expect($(".share").textContent).toContain("草稿");
  expect($(".share").textContent).not.toContain(":0");
  expect(document.querySelector(".share [role=switch]")).toBeNull();
});
it("does not open a browser to a whole subnet or port zero", async () => {
  await mount({
    ...state,
    peers: [
      {
        ...peer,
        services: [
          { ...resource, ip: "10.22.0.0/16", port: 0, route: "ready" },
        ],
      },
    ],
  });
  await click("nav button:first-child");
  await click("button.identity");
  expect($(".service").textContent).toContain("全部 TCP 端口");
  expect(document.querySelector(".service .actions button")).toBeNull();
});

it("shows the current service transport and its own latency", async () => {
  await mount({
    ...state,
    peers: [{ ...peer, transport: "direct", latency: 7 }],
  });
  expect(document.body.textContent).toContain("在线 · 7 ms");
  await click(".settingsButton");
  expect($(".diagnostics").textContent).toContain("已直连 · 7 ms");
  expect(document.body.textContent).not.toContain("EasyTier");
  expect(document.body.textContent).not.toContain("已中继");
});

it("shows a quiet path icon per device and the full service path in details", async () => {
  await mount({
    ...state,
    peers: [peer, { ...peer, id: "relay", name: "远程 Mac", transport: "relay" }],
  });
  expect(document.body.textContent).not.toMatch(/已中继|已直连/);
  expect($(".servicePath.direct").title).toBe("服务访问 · 已直连");
  expect($(".servicePath.relay").title).toBe("服务访问 · 已中继");
  await click('[aria-label="远程 Mac 的设备设置"]');
  expect($(".servicePath.relay").getAttribute("aria-label")).toBe("服务访问 · 已中继");
  expect($(".diagnostics").textContent).toContain("已中继 · 12 ms");
  await click("nav button:first-child");
  await click('[aria-label="家庭 Windows 的设备设置"]');
  expect($(".diagnostics").textContent).toContain("已直连 · 12 ms");
});

it("updates the service path without inferring a path from latency or online status", async () => {
  await mount({ ...state, peers: [{ ...peer, transport: "idle" }] });
  expect(document.querySelector(".servicePath")).toBeNull();
  let revision = 1;
  for (const [status, transport, label] of [
    ["online", "joining", null],
    ["online", "relay", "已中继"],
    ["online", "direct", "已直连"],
    ["online", "mixed", "直连和中继"],
    ["online", "unknown", null],
    ["online", undefined, null],
    ["offline", "direct", null],
    ["paused", "relay", null],
  ]) {
    ipc.mockResolvedValueOnce({
      ...state, revision: ++revision, peers: [{ ...peer, status, transport }],
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(1100); });
    const icon = document.querySelector('.badge [role="img"]');
    if (label) expect(icon?.getAttribute("aria-label")).toBe("服务访问 · " + label);
    else expect(icon).toBeNull();
  }
});

it("does not present idle authorization sync as a direct or relay path", async () => {
  await mount({ ...state, peers: [{ ...peer, transport: "idle", latency: 0,
    localReport: { stage: "idle", attempts: 0, seconds: 0 } }] });
  await click(".settingsButton");
  expect($(".diagnostics").textContent).toContain("等待访问");
  expect($(".diagnostics").textContent).not.toMatch(/已直连|已中继|并行通道/);
  await click(".historyLink");
  expect($("h1").textContent).toBe("访问记录");
  await click("header .back");
  expect($("h1").textContent).toBe("设备详情");
});

it("keeps separate entries opt-in and distinguishes TCP reachability from system access", async () => {
  const svc = {
    ...resource,
    endpoint: true,
    route: "endpoint",
    ip: "127.0.0.1",
  };
  const active = {
    ...state,
    access: { phase: "ready", count: 0, note: "" },
    peers: [{ ...peer, services: [svc] }],
  };
  await mount(active);
  await click("nav button:first-child");
  await click("button.identity");
  expect(document.querySelector(".tools")).toBeNull();
  await click(".service .icon");
  expect($(".service").textContent).toContain("TCP 连接尚未验证");
  expect(document.querySelector(".service .copy")).toBeNull();
  ipc.mockResolvedValueOnce({
    ...active,
    revision: 2,
    peers: [{ ...peer, services: [{ ...svc, health: "reachable" }] }],
  });
  await click(".tools button:first-of-type");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "check", peer: "win", id: "res" },
  });
  expect($(".service").textContent).toContain("TCP 连接成功");
  ipc.mockResolvedValueOnce({
    ...active,
    revision: 3,
    peers: [{ ...peer, services: [{ ...svc, entry: 38080 }] }],
  });
  await click(".tools button:last-child");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "entry", enabled: true, peer: "win", id: "res" },
  });
  expect($<HTMLInputElement>(".service .copy input").value).toBe(
    "127.0.0.1:38080",
  );
  expect($(".service").textContent).toContain("关闭独立入口");
});
it("pins a selected DNS answer and clears earlier selections", async () => {
  await addShare();
  await input(field, "project.office.example:8443");
  await click(recipient);
  ipc.mockResolvedValueOnce(["203.0.113.1", "2001:db8::1"]);
  await click(".shareAdvanced button:not([role=combobox])");
  expect(ipc).toHaveBeenLastCalledWith("resolve_name", {
    name: "project.office.example",
  });
  await pick("授权地址", "2001:db8::1");
  expect($<HTMLButtonElement>("form .primary").disabled).toBe(true);
  await confirmShare({
    kind: "endpoint",
    port: 8443,
    ip: "2001:db8::1",
    domain: "project.office.example",
  });
});
it("counts an independent entry once and preserves the DNS name for TLS", async () => {
  const svc = {
    ...resource,
    domain: "dev.example.test",
    ip: "::1",
    port: 443,
    endpoint: true,
    entry: 38567,
    route: "endpoint",
  };
  await mount({
    ...state,
    access: { phase: "ready", count: 0, note: "" },
    peers: [{ ...peer, services: [svc] }],
  });
  expect($("header").textContent).toContain("已接入 1 项服务");
  await click("button.identity");
  await click(".service .icon");
  await click("nav button:first-child");
  expect($<HTMLButtonElement>(".service .actions button").disabled).toBe(true);
  const commands = Array.from(
    document.querySelectorAll<HTMLInputElement>(".service .copy input"),
  ).map((e) => e.value);
  expect(commands).toContain(
    'curl --noproxy "dev.example.test" --connect-to "dev.example.test:443:127.0.0.1:38567" "https://dev.example.test:443/"',
  );
});

it.each([
  { domain: "git.office.test", ip: "::1", label: "原域名" },
  { domain: "", ip: "203.0.113.45", label: "原 IP" },
  { domain: "*.example.com", ip: "", label: "通配域名" },
])(
  "receives $label without another prompt and keeps controls in details",
  async ({ domain, ip, label }) => {
    const wildcard = domain.startsWith("*.");
    const svc = {
      ...resource,
      domain,
      ip,
      port: 443,
      endpoint: true,
      dynamic: wildcard,
      route: "endpoint",
      original: "ready",
      originalIP: "198.19.3.4",
    };
    await mount({
      ...state,
      access: { phase: "ready", enabled: true, count: 1, note: "" },
      peers: [{ ...peer, services: [svc] }],
    });
    expect(document.querySelector("dialog")).toBeNull();
    await click("button.identity");
    expect($(".service .badge.online").textContent).toBe("已接入");
    expect($(".service").textContent).not.toContain(label);
    expect(document.querySelector(".tools")).toBeNull();
    expect(document.querySelector(".actions button") !== null).toBe(!wildcard);
    expect($(".service").textContent).not.toContain("不含根域名");
    expect(ipc).toHaveBeenCalledTimes(1);
    await click(".service .icon");
    expect($(".accessMethod").textContent).toContain(label);
    if (wildcard) expect($(".service").textContent).toContain("不含根域名");
    if (!wildcard)
      expect($<HTMLInputElement>(".entry input").value).toBe(
        "https://" + (domain || ip) + ":443/",
      );
    else expect(document.querySelector(".entry")).toBeNull();
    await click(".originalButton");
    expect(ipc).toHaveBeenLastCalledWith("direct", {
      request: expect.objectContaining({
        action: "original",
        enabled: false,
        domain,
        ip,
      }),
    });
  },
);
it("moves the local network without adding a new peer or share target", async () => {
  await mount(state);
  await click("nav button:first-child");
  expect($(".localNetwork").textContent).toContain("本地网络");
  ipc.mockResolvedValueOnce({ ...state, localRank: 1, revision: 2 });
  await click('[aria-label="下移本地网络"]');
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "order", peers: ["win", "this"] },
  });
  expect($(".localNetwork .handle span").textContent).toBe("02");
  await click("nav button:nth-child(2)");
  await click("header button");
  expect(document.querySelectorAll(".choice")).toHaveLength(1);
});
it("submits a wildcard without pinning it", async () => {
  await addShare();
  await input(field, "*.example.com");
  await confirmShare({
    kind: "domain",
    ip: "",
    domain: "*.example.com",
    port: 443,
  });
});
it("keeps remote access enabled while waiting for the first incoming grant", async () => {
  await mount({
    ...state,
    access: { ...state.access, enabled: true },
    peers: [],
  });
  expect(document.querySelector(".network")).toBeNull();
  await click("nav button:last-child");
  expect($(".network [role=switch]").getAttribute("aria-checked")).toBe("true");
  expect($(".network").textContent).toContain("自动接入");
});
it("filters by service, then clears search without modifying grants", async () => {
  await mount();
  await input(".search input", "absent");
  expect(document.querySelector(".device")).toBeNull();
  await click('[aria-label="清空搜索"]');
  expect(document.querySelector(".service")).toBeNull();
  await input(".search input", "109");
  expect($(".service").textContent).toContain("看板");
  expect(ipc).toHaveBeenCalledTimes(1);
});
it.each([
  ["http://192.168.0.139:8088/path", "service", "192.168.0.139", 8088],
  ["https://[2001:db8::1]/", "endpoint", "2001:db8::1", 443],
  ["https://demo.example.com", "website", "", 0],
] as const)(
  "splits %s and clears earlier recipients",
  async (url, kind, ip, port) => {
    await addShare();
    await click(recipient);
    await input(field, url);
    expect($<HTMLInputElement>(recipient).checked).toBe(false);
    await confirmShare({ ip, port, kind });
  },
);
it("limits previews, preserves ranks during search, and remembers the open state", async () => {
  const data = {
    ...state,
    peers: [
      {
        ...peer,
        services: Array.from({ length: 12 }, (_, i) => ({
          ...resource,
          id: "svc" + i,
          name: "面板" + i,
          domain: "box" + i + ".example.com",
        })),
      },
    ],
  };
  await mount(data);
  expect(document.querySelectorAll(".service")).toHaveLength(0);
  expect($(".localNetwork b").textContent).toContain("本机");
  expect(document.querySelector(".localNetwork .settingsButton")).toBeNull();
  await click("button.identity");
  expect(document.querySelectorAll(".service")).toHaveLength(5);
  await input(".search input", "box11.example.com");
  expect(document.querySelectorAll(".service")).toHaveLength(1);
  expect($(".service").textContent).toContain("面板11");
  expect($(".handle span").textContent).toBe("02");
  expect(document.querySelector(".move")).toBeNull();
  await click('[aria-label="清空搜索"]');
  await click(".moreServices");
  expect(document.querySelector(".options")).toBeNull();
  await click(".settingsButton");
  expect($(".options").textContent).toContain("管理共享权限");
  await click(".settingsButton");
  expect(document.querySelectorAll(".service")).toHaveLength(12);
  await click(".back");
  expect(document.querySelectorAll(".service")).toHaveLength(5);
  await act(async () => root.unmount());
  root = createRoot($("#root"));
  await mount(data);
  expect(document.querySelectorAll(".service")).toHaveLength(5);
  expect(ipc).toHaveBeenCalledTimes(2);
});
const tick = async (ms: number) => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
};
it("handles independent applications without an online handshake", async () => {
  const incoming = {
    id: "a",
    number: "715392846",
    name: "家里电脑",
    message: "我是小王",
    created: 1200,
    outgoing: false,
  };
  const remaining = {
    ...incoming,
    id: "b",
    number: "296831547",
    name: "另一台",
    message: "",
  };
  await mount({ ...state, requests: [incoming, remaining] });
  expect(document.querySelectorAll(".request")).toHaveLength(2);
  expect($(".request").textContent).toContain("715 392 846");
  expect($(".requestMessage").textContent).toBe("我是小王");
  ipc.mockResolvedValueOnce({ ...state, requests: [remaining], revision: 2 });
  await click(".request .primary");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "approve", id: "a" },
  });
  expect(document.querySelectorAll(".request")).toHaveLength(1);
  await click(".request .actions button:nth-child(2)");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "decline", id: "b" },
  });
});
it("confirms blocking and lets a user undo it in settings", async () => {
  await mount({
    ...state,
    requests: [
      {
        id: "b",
        number: "296831547",
        name: "另一台",
        created: 1000,
        outgoing: false,
      },
    ],
  });
  await click(".request .text");
  ipc.mockResolvedValueOnce({ ...state, revision: 2, blocked: ["296831547"] });
  await click("dialog .red");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "block", id: "b" },
  });
  await click("nav button:last-child");
  const unblock = Array.from(document.querySelectorAll("button")).find(
    (b) => b.textContent === "解除屏蔽",
  );
  await act(async () => unblock!.click());
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "unblock", id: "296831547" },
  });
});
it("allows an empty verification message and preserves input on errors", async () => {
  await mount();
  await click("header button");
  await input("dialog input", "123456789");
  ipc.mockResolvedValueOnce({ error: "已有申请" });
  await click("dialog .primary");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "request", id: "123456789", message: "" },
  });
  expect($("dialog").textContent).toContain("已有申请");
  expect($<HTMLInputElement>("dialog input").value).toBe("123456789");
});
it("shows per-device transport, standby, peer version and source conflicts", async () => {
  await mount({
    ...state,
    access: { phase: "ready", enabled: true, count: 1, note: "" },
    peers: [
      {
        ...peer,
        version: "0.12.0",
        transport: "direct",
        control: "直连 · 已接管",
        engine: "已直连",
        pathFailure: "直连曾中断",
        services: [
          {
            ...resource,
            dynamic: true,
            endpoint: true,
            domain: "*.example.org",
            ip: "",
            original: "conflict",
            route: "endpoint",
            source: "工作站",
          },
        ],
      },
    ],
  });
  await click(".settingsButton");
  await click(".diagnostics summary");
  const text = $(".diagnostics").textContent;
  for (const value of ["LinkX 0.12.0", "12 ms", "已接管", "直连曾中断"]) {
    expect(text).toContain(value);
  }
  expect($(".service .badge").textContent).toBe("其他设备优先");
  await click(".service .icon");
  expect($(".service").textContent).toContain("优先使用 工作站");
  expect(document.querySelector(".service .badge.online")).toBeNull();
});

it("requires renewed consent to expand a legacy wildcard to a website", async () => {
  await openShares([
    {
      ...shared,
      ip: "",
      domain: "*.google.com",
      port: 80,
      dynamic: true,
      endpoint: true,
    },
  ]);
  await click(".shareTarget");
  expect($<HTMLTextAreaElement>(field).value).toBe("*.google.com:80");
  await input(field, "google.com");
  expect($<HTMLButtonElement>("form .primary").disabled).toBe(true);
  await click(recipient);
  await click(".siteOptions label:nth-child(2) input");
  expect($<HTMLInputElement>(recipient).checked).toBe(false);
  await confirmShare({
    id: "res",
    kind: "website",
    domain: "google.com",
    website: { subdomains: true, http: false, https: true, system: true },
  });
});
it("checks only a normalized website on demand and discards path and query", async () => {
  await addShare();
  for (const v of [
    "https://user:pw@example.org/",
    "https://example.org:8088",
    "127.0.0.1",
    "*.example.org",
  ]) {
    await input(field, v);
    expect(document.querySelector(".siteCheck")).toBeNull();
  }
  await input(field, "https://Example.org/path?key=example#section");
  expect(ipc).toHaveBeenCalledTimes(1);
  ipc.mockResolvedValueOnce({
    results: [{ port: 443, route: "系统代理", status: 200 }],
  });
  await click(".siteCheck button");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: {
      action: "probewebsite",
      domain: "example.org",
      website: { subdomains: false, http: false, https: true, system: true },
    },
  });
  expect($(".siteCheck").textContent).toContain("响应 200");
  await input(field, "other.example.org");
  expect($(".siteCheck").textContent).not.toContain("响应 200");
  await click(".siteOptions label:nth-child(1) input");
  await click(".siteOptions label:nth-child(2) input");
  expect(document.querySelector(".siteCheck")).toBeNull();
  expect($<HTMLButtonElement>(".shareEditor .actions .text").disabled).toBe(
    true,
  );
});
it("retains saved website options without testing on page load", async () => {
  await openShares([
    {
      ...shared,
      ip: "",
      domain: "example.com",
      port: 443,
      dynamic: true,
      endpoint: true,
      website: { https: true, http: false, subdomains: false, system: false },
    },
  ]);
  expect($(".share").textContent).toContain("直接连接");
  expect(ipc).toHaveBeenCalledTimes(1);
  await click(".shareTarget");
  expect($<HTMLTextAreaElement>(field).value).toBe("example.com");
  expect(document.querySelectorAll(".siteOptions input:checked")).toHaveLength(
    1,
  );
  expect($<HTMLInputElement>(recipient).checked).toBe(true);
});
it("edits old grants without silently adding protocols", async () => {
  await openShares([{ ...shared, port: 0 }]);
  await click(".shareTarget");
  await input(field, "192.168.12.45");
  expect($(".scopePreview").textContent).toContain("全部 TCP 端口");
  await confirmShare({ protocol: "", ping: false, id: "res" });
});
it("saves a multiline batch atomically and excludes duplicate ports", async () => {
  await addShare();
  await input(field, "10.0.1.4:80,80");
  expect($("form [role=alert]").textContent).toContain("端口");
  await input(field, "10.0.1.4:8087,8088\nhttps://example.org/a?b");
  await click(recipient);
  await click("form .primary");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: {
      action: "batch",
      stamp: "v1",
      items: [
        expect.objectContaining({
          ports: [8087, 8088],
          protocol: "",
          peers: ["win"],
        }),
        expect.objectContaining({
          domain: "example.org",
          website: {
            https: true,
            http: false,
            subdomains: false,
            system: true,
          },
        }),
      ],
    },
  });
});
it("allows UDP only and explicit ping after renewed consent", async () => {
  await addShare();
  await input(field, "10.0.1.4");
  await click(recipient);
  await pick("网络协议", "UDP");
  await click(".shareAdvanced .choice input");
  expect($<HTMLInputElement>(recipient).checked).toBe(false);
  await confirmShare({ kind: "host", protocol: "udp", ping: true });
});
it("copies only missing permissions and submits removals with the original revision", async () => {
  await mount({
    ...state,
    peers: [peer, { ...peer, id: "mac", name: "Mac" }],
    rules: [
      shared,
      { ...shared, id: "more", peers: ["mac"] },
      { ...shared, id: "draft", peers: [] },
    ],
  });
  await click("[aria-label='家庭 Windows 的设备设置']");
  await click(".permissionsButton");
  await pick("从其他设备复制权限", "Mac");
  expect($(".permissionHeading").textContent).toContain("已选 2 / 2");
  expect($(".permissionHint").textContent).toContain("新增 1 项");
  expect(document.querySelectorAll(".permissionList input")).toHaveLength(2);
  expect(document.querySelector("[role=combobox]")).toBeNull();
  await click(".permissionList input");
  await click("form .primary");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: {
      action: "permissions",
      stamp: "v1",
      id: "win",
      selection: ["more"],
    },
  });
});
it("filters paused shares and copies without any recipients", async () => {
  await openShares([
    shared,
    { ...shared, id: "more", enabled: false, name: "停用项" },
  ]);
  await click(".shareFilters button:nth-child(3)");
  expect(document.querySelectorAll(".shareTarget")).toHaveLength(1);
  await click(".share .icon");
  await click(".shareActions button:nth-of-type(2)");
  expect($<HTMLInputElement>(recipient).checked).toBe(false);
  expect($("dialog").textContent).toContain("复制共享");
});
it("distinguishes negotiated network facts and copies only reduced diagnostics", async () => {
  const local = {
    stage: "relay",
    udp: "SymmetricEasyInc",
    tcp: "",
    mapped: true,
    ipv6: false,
    coordinator: "both",
    attempts: 9,
    code: 2,
    seconds: 36,
    restarts: 0,
  };
  const remote = {
    ...local,
    udp: "Symmetric",
    coordinator: "connected",
    code: 5,
    attempts: 8,
  };
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  await mount({
    ...state,
    peers: [
      {
        ...peer,
        version: "0.32.0",
        transport: "relay",
        relayed: true,
        reports: true,
        localReport: local,
        remoteReport: remote,
      },
    ],
  });
  await click(".settingsButton");
  await click(".diagnostics summary");
  for (const value of [
    "对称型 · 端口递增",
    "服务路径由网络组件自动选择",
    "尚无虚拟网络路由",
    "等待通道超时",
    "已中继",
  ]) {
    expect($(".pathCompare").textContent).toContain(value);
  }
  await click(".pathFoot button");
  const result = writeText.mock.calls[0][0];
  expect(result).toContain("本机 / 对端");
  for (const secret of [peer.name, resource.ip, self.number, resource.name])
    expect(result).not.toContain(secret);
});
it.each([
  ["idle", "等待访问"], ["joining", "建立服务通道"], ["mixed", "直连和中继"],
  ["unknown", "路径待确认"], [undefined, "路径待确认"],
])("reports %s without assuming a direct connection", async (transport, label) => {
  await mount({ ...state, peers: [{ ...peer, transport, localReport: {stage: transport || "unknown"} }] });
  await click(".settingsButton");
  await click(".diagnostics summary");
  expect($(".pathCompare").textContent).toContain("等待对端报告");
  expect($(".pathCompare").textContent).toContain(label);
  expect($(".diagnostics").textContent).not.toMatch(/已直连|并行通道|直连备用|0\.15\.0/);
});

it("separates service traffic and authorization sync in direct diagnostics and clipboard", async () => {
  const report = {
    stage: "direct",
    lanes: 6,
    relayLanes: 2,
    onlineMS: 1847,
    directMS: 3120,
    drops: 1, lastDrop: "closed", recoveryMS: 850, lastConnectMS: 320,
    activeDirect: 5,
    activeRelay: 1,
    mapped: true,
    ipv6: false,
    udp: "FullCone",
    tcp: "",
    attempts: 3,
    seconds: 0,
    code: 0,
  };
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  await mount({
    ...state,
    peers: [
      {
        ...peer,
        transport: "direct",
        control: "加密同步 · 自动组网",
        engine: "已直连",
        downloadRate: 2097152,
        uploadRate: 2048,
        assets: true,
        saved: 1048576,
        localReport: report,
        remoteReport: report,
        reports: true,
      },
    ],
  });
  await click(".settingsButton");
  await click(".diagnostics summary");
  expect($(".diagnostics").textContent).not.toMatch(
    /EasyTier|直连引擎|直连进度/i,
  );
  await click(".pathFoot button");
  const copied = writeText.mock.calls[0][0];
  expect(copied).toContain("服务访问 已直连 · 12 ms\n授权同步 加密同步 · 自动组网");
  expect(copied).toContain("授权同步就绪 / 1.8 秒");
  expect(copied).toContain("首次观察到直连 / 3.1 秒");
  expect(copied).not.toMatch(/并行通道|活动连接|可用到直连|中继数据通道/);
  expect(copied).toContain("下载 2.0 MB/s · 上传 2.0 KB/s");
  expect(copied).toContain("静态资源压缩 本次连接已节省 1.0 MB");
  expect(copied).not.toMatch(/EasyTier|WebRTC/i);
});

it("presents old path events without the implementation name", async () => {
  await mount({
    ...state,
    logs: [{ at: 1, device: "工作站", event: "新连接已切换到 EasyTier 直连" }],
  });
  await click("nav button:nth-child(2)");
  await click(".historyLink");
  expect($(".log b").textContent).toBe("新连接已切换到直连");
});

it("keeps phase timing and actual path counters in the copyable diagnostics", async () => {
  const localReport = {
    stage: "direct",
    lanes: 2,
    want: 2,
    mapped: true,
    ipv6: false,
    udp: "",
    tcp: "",
    code: 0,
    outbound: { protocol: "quic", events: [[2, 1500]], history: [{ms: 5, tcp:"FullCone", udp:"Symmetric"}] },
    startup: {
      coordinatorMS: 56,
      natMS: 3011,
      udpMS: 3200,
      pathMS: 4610,
      origin: 1,
    },
    performance: {
      outgoingBytes: [100, 20, 3],
      directBytes: 3145728,
      relayBytes: 512,
      openMS: 7,
      firstMS: 123, quicSetupMS: 218, quicFallbacks: 0,
      failedOpens: 3, networks: 1, recovered: 2, probeMiss: 4, responseFailures: 3,
    },
  };
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  await mount({ ...state, peers: [{ ...peer, localReport, reports: true }] });
  await click(".settingsButton");
  await click(".diagnostics summary");
  expect($(".pathCompare").textContent).not.toContain("并行通道");
  await click(".pathFoot button");
  const report = writeText.mock.calls[0][0];
  expect(report).toContain("我访问对方（B） / 100 · 20 · 3 / —");
  expect(report).not.toContain("直连流量");
  expect(report).not.toContain("中继流量");
  expect(report).toContain("业务传输 / QUIC / —");
  expect(report).toContain("QUIC 协商与认证 / 218 ms / —");
  expect(report).toContain("QUIC 回退到加密 TCP / 0 次 / —");
  expect(report).toContain("首字节 / 123 ms / —");
  expect(report).toContain("原网络恢复成功次数 / 2 / —");
  expect(report).toContain("心跳超时复核次数 / 4 / —");
  expect(report).toContain("应答中断或超时 / 3 / —");
  expect(report).toContain("本端接入协调节点 / 56 ms / —");
  expect(report).toContain("底层路径接入 / 4.6 秒 / —");
  expect(report).toContain("首条接入路径 / UDP / —");
  expect(report).toContain("UDP 后续协商 / — / —");
  expect(report).toContain("TCP 调度 2 次，最近 1.5 秒");
  expect(report).toContain("5 ms · UDP 对称型 · TCP 全锥型");
});

const websiteGrants = ["*.example.com", "example.com"].flatMap((domain) =>
  [80, 443].map((port) => ({
    ...resource,
    name: "Google",
    group: "site",
    site: true,
    domain,
    port,
    ip: "",
    id: domain + ":" + port,
    dynamic: true,
    endpoint: true,
    route: "endpoint",
    original: "ready",
  })),
);
const receiving = (services: unknown[]) => ({
  ...state,
  access: { phase: "ready", count: services.length, note: "" },
  peers: [{ ...peer, services }],
});
it("previews six rules from nine grants and opens the website root over HTTPS", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  const others = Array.from({ length: 5 }, (_, i) => ({
    ...resource,
    id: "board" + i,
    group: "board" + i,
    route: "ready",
    port: 8080 + i,
  }));
  await mount(receiving([...websiteGrants, ...others]));
  expect($("header").textContent).toContain("已接入 6 项服务");
  expect($("button.identity").textContent).toContain("收到 6 项服务");
  await click("button.identity");
  expect(document.querySelectorAll(".service")).toHaveLength(5);
  expect($(".moreServices").textContent).toContain("查看全部 6 项服务");
  expect($(".serviceTarget").textContent).toContain("example.com· 包含子域名");
  expect($(".service").textContent).not.toContain("*.");
  await click(".service .copyAddress");
  expect(writeText).toHaveBeenCalledWith("example.com");
  await click(".service .actions button");
  expect(ipc).toHaveBeenLastCalledWith("open_service", {
    id: "example.com:443",
    peer: "win",
    https: true,
  });
  await input(".search input", "*.example.com:80");
  expect(document.querySelectorAll(".service")).toHaveLength(1);
  await click(".service .icon");
  expect(document.querySelectorAll(".serviceParts button")).toHaveLength(4);
  await click(".serviceParts button:nth-child(2)");
  await click(".partActions .text");
  expect(ipc).toHaveBeenLastCalledWith("open_service", {
    id: "example.com:80",
    peer: "win",
    https: false,
  });
  await click(".serviceParts button:nth-child(3)");
  expect(document.querySelector(".partActions .text")).toBeNull();
  await click(".originalButton");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: expect.objectContaining({
      action: "original",
      id: "*.example.com:443",
      peer: "win",
      enabled: false,
    }),
  });
});
it("keeps failed HTTPS visible without silently opening HTTP", async () => {
  await mount(
    receiving(
      websiteGrants.map((s) =>
        s.id === "example.com:443" ? { ...s, original: "failed" } : s,
      ),
    ),
  );
  await click("button.identity");
  expect($("header").textContent).toContain("已接入 0 项服务 · 部分接入 1 项");
  expect($(".serviceSummary .badge").textContent).toBe("部分接入");
  expect(document.querySelector(".serviceSummary .actions button")).toBeNull();
  await click(".service .icon");
  expect($(".partHeading").textContent).toContain("3 / 4");
  expect($(".serviceParts .badge").textContent).toBe("接入失败");
  await click(".tools button");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "check", id: "example.com:443", peer: "win" },
  });
});
it("separates identical legacy targets and independent rule IDs", async () => {
  await mount(
    receiving(
      ["A", "B", undefined, undefined].map((group, i) => ({
        ...resource,
        id: "s" + i,
        group,
        route: "ready",
      })),
    ),
  );
  await click("button.identity");
  expect(document.querySelectorAll(".service")).toHaveLength(4);
});
it("keeps all ports and protocols when one port matches and checks only the selection", async () => {
  const services = [8088, 8087].flatMap((port) =>
    ["", "udp"].map((protocol) => ({
      ...resource,
      id: protocol + port,
      port,
      protocol,
      route: "ready",
      group: "app",
    })),
  );
  await mount(receiving(services));
  await input(".search input", "8087");
  expect(document.querySelectorAll(".service")).toHaveLength(1);
  await click(".serviceSummary .actions button");
  expect(document.querySelectorAll(".serviceParts button")).toHaveLength(4);
  await click(".serviceParts button:nth-child(4)");
  expect(document.querySelector(".tools button")).toBeNull();
  expect(document.querySelector(".partActions .text")).toBeNull();
  await click(".serviceParts button:nth-child(3)");
  await click(".tools button");
  expect(ipc).toHaveBeenLastCalledWith("direct", {
    request: { action: "check", peer: "win", id: "8087" },
  });
});
it("groups ranges with Ping, keeps local priority distinct and never opens a subnet", async () => {
  await mount(
    receiving(
      ["", "udp", "ping"].map((protocol) => ({
        ...resource,
        port: 0,
        ip: "10.0.0.0/24",
        route: "local",
        protocol,
        id: "s" + protocol,
        group: "office",
      })),
    ),
  );
  await click("button.identity");
  expect(document.querySelectorAll(".service")).toHaveLength(1);
  expect($(".service .badge").textContent).toBe("本机优先");
  expect($(".serviceTarget").textContent).toContain("TCP + UDP + Ping");
  await click(".service .icon");
  expect(document.querySelectorAll(".serviceParts button")).toHaveLength(3);
  expect(document.querySelector(".service .actions button")).toBeNull();
});
it("counts local entries once and copies the listening address rather than the target", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  await mount(
    receiving([
      {
        ...resource,
        entry: 38123,
        endpoint: true,
        route: "endpoint",
        issueKind: "paused",
      },
    ]),
  );
  await click("button.identity");
  expect($(".service .badge").textContent).toBe("已接入");
  await click(".copyAddress");
  expect(writeText).toHaveBeenCalledWith("127.0.0.1:38123");
});
it("does not count stale routes when remote access is off", async () => {
  const data = receiving(websiteGrants);
  await mount({
    ...data,
    access: { phase: "off", enabled: false, note: "", count: 0 },
  });
  await click("button.identity");
  expect($("header").textContent).toContain("已接入 0 项服务");
  expect($(".serviceSummary .badge").textContent).toBe("远程访问已关闭");
  expect(document.querySelector(".serviceSummary .actions button")).toBeNull();
});
it("updates the selected grant after a withdrawal without retaining stale operations", async () => {
  await mount(receiving(websiteGrants));
  await click("button.identity");
  await click(".service .icon");
  await click(".serviceParts button:nth-child(2)");
  ipc.mockResolvedValueOnce({
    ...receiving(websiteGrants.filter((s) => s.port === 443)),
    revision: 2,
  });
  await click(".tools button");
  expect(document.querySelectorAll(".serviceParts button")).toHaveLength(2);
  expect($(".serviceParts button[aria-pressed=true]").textContent).toContain(
    "example.com:443",
  );
  await click(".partActions .text");
  expect(ipc).toHaveBeenLastCalledWith("open_service", {
    id: "example.com:443",
    peer: "win",
    https: true,
  });
});

it("counts active visitors once and separates incoming from outgoing history", async () => {
  await mount({
    ...state,
    peers: [{...peer, sharing: {recent: true, open: 6, upload: 2048}}],
    rules: [{...resource, enabled: true, available: true, peers: [peer.id]}],
    logs: [
      {at: 4, device: "A", event: "本机访问 · 文档"},
      {at: 3, device: "A", event: "对方访问 · 看板"},
      {at: 1, device: "A", event: "设备上线"},
    ],
  });
  await click("nav button:nth-child(2)");
  expect($(".usage summary").textContent).toContain("1 台正在访问");
  expect($(".usage summary").textContent).toContain("2.0 KB/s");
  expect($(".usage .row").textContent).toContain("6 条连接");
  await click(".historyLink");
  await click(".shareFilters button:nth-child(2)");
  expect(document.querySelectorAll(".log")).toHaveLength(1);
  expect($(".log").textContent).toContain("本机访问");
  await click(".shareFilters button:nth-child(3)");
  expect(document.querySelectorAll(".log")).toHaveLength(1);
  expect($(".log").textContent).toContain("对方访问");
});

const openPermissions = async (rules: unknown[]) => {
  await mount({ ...state, peers: [peer, { ...peer, id: "mac", name: "Mac" }], rules });
  await click(".settingsButton");
  await click(".permissionsButton");
};
it("offers a single next step without granting anything on an empty device", async () => {
  await openPermissions([]);
  expect($("dialog").textContent).toContain("还没有共享服务");
  expect(document.querySelector("dialog form, dialog [role=combobox]")).toBeNull();
  await click(".permissionEmpty button");
  expect($("dialog h2").textContent).toBe("添加共享");
  expect(document.querySelector("dialog input:checked")).toBeNull();
  expect(ipc).toHaveBeenCalledTimes(1);
});
it("takes draft-only permission management directly to drafts", async () => {
  await openPermissions([{ ...shared, enabled: false, peers: [] }]);
  expect($("dialog").textContent).toContain("查看草稿");
  await click(".permissionEmpty button");
  expect($("h1").textContent).toBe("我的共享");
  expect($(".shareFilters [aria-pressed=true]").textContent).toContain("草稿");
  expect(ipc).toHaveBeenCalledTimes(1);
});
it("hides irrelevant copy sources and restores the original permissions", async () => {
  await openPermissions([shared]);
  expect(document.querySelector("dialog [role=combobox]")).toBeNull();
  await click(".permissionList input");
  expect($(".permissionHint").textContent).toContain("断开");
  await click(".permissionHeading .text");
  expect($<HTMLInputElement>(".permissionList input").checked).toBe(true);
  expect($<HTMLButtonElement>("dialog .primary").disabled).toBe(true);
});
it("supports keyboard selection and Escape without submitting the dialog", async () => {
  await addShare();
  await input(field, "10.0.0.42:8000");
  const box = $('[aria-label="网络协议"]');
  const press = async (key: string) => act(async () => {
    box.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  });
  await press("ArrowDown");
  await press("Escape");
  expect(document.querySelector("[role=listbox]")).toBeNull();
  expect(box.textContent).toBe("TCP");
  await press("End");
  await press("Enter");
  expect(box.textContent).toBe("TCP + UDP");
  expect(ipc).toHaveBeenCalledTimes(1);
});
it("blocks permission changes when the snapshot is stale", async () => {
  await openPermissions([shared]);
  await click(".permissionList input");
  ipc.mockResolvedValueOnce({ ...state, rules: [shared], stamp: "v2", revision: 2 });
  await tick(1200);
  expect($("dialog [role=alert]").textContent).toContain("重新打开");
  expect(document.querySelector("dialog form")).toBeNull();
});
