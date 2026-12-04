/* Loopback current design snapshot. No network, credentials or product commands are used here. */
(function (root, factory) {
  if (typeof module === "object" && module.exports) module.exports = factory();
  else root.DesignCurrent = factory();
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  const STATES = (typeof globalThis !== "undefined" && globalThis.DESIGN_STATES) || require("../states/index.js");

  const SCENE_META = {
    "popover-list": { viewport: "popover", title: "Popover 列表" },
    "popover-detail-awaiting-review": { viewport: "popover", title: "等待验收详情" },
    "popover-sheet-snooze": { viewport: "popover", title: "稍后提醒" },
    "settings-connectors": { viewport: "settings", title: "连接器" },
    "settings-agents": { viewport: "settings", title: "智能体接入" },
    "settings-notifications": { viewport: "settings", title: "通知" },
    "popover-list-executor-offline": { viewport: "popover", title: "执行者离线" },
    "popover-detail-rework": { viewport: "popover", title: "返工详情" },
    "popover-detail-third-party-unassigned": { viewport: "popover", title: "第三方未指派" },
    "popover-detail-artifact-missing": { viewport: "popover", title: "成果文件缺失" },
    "popover-list-connection-not-running": { viewport: "popover", title: "服务未运行" },
    "settings-agents-routing": { viewport: "settings", title: "智能体路由" }
  };

  const ICONS = {
    plus: '<path d="M12 5v14M5 12h14"/>',
    gear: '<circle cx="12" cy="12" r="3"/><path d="M19 15a2 2 0 0 0 .3 2.2l.1.1-2.8 2.8-.1-.1A2 2 0 0 0 14 19a2 2 0 0 0-1.2 1.8V21h-4v-.2A2 2 0 0 0 7 19a2 2 0 0 0-2.2.3l-.1.1-2.8-2.8.1-.1A2 2 0 0 0 3 14a2 2 0 0 0-1.8-1.2H1v-4h.2A2 2 0 0 0 3 7a2 2 0 0 0-.3-2.2l-.1-.1 2.8-2.8.1.1A2 2 0 0 0 8 3a2 2 0 0 0 1.2-1.8V1h4v.2A2 2 0 0 0 14 3a2 2 0 0 0 2.2-.3l.1-.1 2.8 2.8-.1.1A2 2 0 0 0 19 8a2 2 0 0 0 1.8 1.2H21v4h-.2A2 2 0 0 0 19 15z"/>',
    pin: '<path d="M9 4h6l-1 6 3 3v2H7v-2l3-3-1-6zM12 15v6"/>',
    left: '<path d="m15 18-6-6 6-6"/>',
    right: '<path d="m9 18 6-6-6-6"/>',
    check: '<path d="m5 12 4 4L19 6"/>',
    clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
    tray: '<path d="M4 5h16v14H4zM4 13h4l2 2h4l2-2h4"/>',
    terminal: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3M13 15h4"/>',
    bell: '<path d="M6 16V9a6 6 0 0 1 12 0v7l2 2H4l2-2zM10 20h4"/>',
    shield: '<path d="M12 3 4 6v5c0 5 3 8 8 10 5-2 8-5 8-10V6l-8-3z"/>',
    plug: '<path d="M8 3v5M16 3v5M6 8h12v3a6 6 0 0 1-12 0V8zM12 17v4"/>',
    file: '<path d="M6 3h8l4 4v14H6zM14 3v5h4"/>',
    alert: '<path d="M12 3 2 21h20L12 3zM12 9v5M12 18h.01"/>',
    undo: '<path d="M9 7 4 12l5 5M4 12h9a6 6 0 0 1 6 6"/>',
    search: '<circle cx="11" cy="11" r="6.5"/><path d="m16 16 4 4"/>',
    x: '<path d="M6 6l12 12M18 6 6 18"/>'
  };

  function esc(value) {
    return String(value ?? "").replace(/[&<>"']/g, ch => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[ch]));
  }

  function icon(name) {
    return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${ICONS[name] || ICONS.file}</svg>`;
  }

  function button(action, label, kind = "normal", symbol = null, disabled = false, extra = "") {
    const cls = kind === "normal" ? "btn" : `btn btn-${kind}`;
    const dis = disabled ? ` disabled aria-disabled="true"` : "";
    return `<button class="${cls}" type="button" data-demo-action="${esc(action)}"${dis}${extra ? " " + extra : ""}>${symbol ? icon(symbol) : ""}<span>${esc(label)}</span></button>`;
  }

  function iconButton(action, label, symbol, disabled = false, extra = "") {
    const dis = disabled ? ` disabled aria-disabled="true"` : "";
    return `<button class="btn btn-quiet icon-button" type="button" data-demo-action="${esc(action)}" aria-label="${esc(label)}"${dis}${extra ? " " + extra : ""}>${icon(symbol)}</button>`;
  }

  function toolbar(scene) {
    return `<header class="popover-toolbar"><h1>回环</h1><span class="subtitle">${esc(scene.subtitle || "")}</span><span class="toolbar-spacer"></span>${iconButton("toggle-pin", "固定窗口", "pin")}${iconButton("quick-record", "快速记录", "plus", !!scene.stale)}${iconButton("open-settings", "设置", "gear")}</header>`;
  }

  function nav(title) {
    return `<header class="popover-nav">${button("back", "回环", "quiet", "left", false, 'aria-label="返回回环"')}<h2>${esc(title)}</h2></header>`;
  }

  function statusbar(warnings = []) {
    return `<footer class="popover-statusbar">${iconButton("archive", "查看已闭环事项", "tray")}<span class="status-spacer"></span>${warnings.map(w => `<span class="status-warning">${icon("alert")}${esc(w)}</span>`).join("")}</footer>`;
  }

  function banner(data) {
    if (!data) return "";
    return `<div class="shell-banner">${icon("alert")}<div><strong>${esc(data.title)}</strong>${data.primary ? `<div class="banner-actions">${button("start-service", data.primary.label, "quiet")}</div>` : ""}</div></div>`;
  }

  function leading(item) {
    if (item.state === "in_progress") {
      if (item.plan && item.plan.length) return `<span class="progress-ring" aria-hidden="true"></span>`;
      return `<span class="spinner" aria-hidden="true"></span>`;
    }
    if (item.state === "awaiting_review") return `<span class="status-dot solid"></span>`;
    return `<span class="status-dot hollow"></span>`;
  }

  function quickAction(action) {
    const labels = { complete: "完成", snooze: "稍后", answer: "回答", handle: "处理", assign: "指派", wake: "现在处理" };
    return `<button class="quick-action" type="button" data-demo-action="${action}" aria-label="${labels[action]}">${labels[action]}</button>`;
  }

  function stepList(plan, offline) {
    return `<ul class="steps">${plan.map(step => {
      const cls = step.status === "done" ? "done" : step.status === "doing" ? (offline ? "current idle" : "current") : "todo";
      return `<li class="${cls}">${icon(step.status === "done" ? "check" : step.status === "doing" ? "clock" : "file")}<span>${esc(step.title)}</span></li>`;
    }).join("")}</ul>`;
  }

  function expansion(item) {
    if (!item.expanded) return "";
    return `<div class="running-expansion"><div class="progress-track"><span style="width: 50%"></span></div>${stepList(item.plan, item.holderOffline)}${item.progressText ? `<p class="progress-text">${esc(item.progressText)}</p>` : ""}${button("open-detail", "查看详情", "link")}</div>`;
  }

  function row(item) {
    const holder = STATES.clients[item.holder];
    let meta = item.eligibilityLabel || item.snoozeLabel || "";
    if (item.state === "awaiting_review") meta = `等待验收 · ${holder ? holder.displayName : "Cindy"} · ${item.originChannel}`;
    if (item.state === "in_progress") {
      meta = item.holderOffline ? "执行者离线 · 任务已保留" : `${holder.displayName} · ${item.plan.find(s => s.status === "doing")?.title || item.progressText} · 刚刚更新`;
    }
    const quick = (item.quickActions || []).map(quickAction).join("");
    return `<div class="list-row ${item.expanded ? "expanded" : ""}" data-item-id="${esc(item.id)}">${leading(item)}<button class="row-main" type="button" data-demo-action="${item.clickExpands ? "toggle-expanded" : "open-detail"}" data-item-id="${esc(item.id)}"><span class="row-title">${esc(item.title)}</span><span class="row-meta">${esc(meta)}</span></button><span class="row-trailing">${quick || icon("right")}</span></div>${expansion(item)}`;
  }

  function section(title, items, empty, collapsible = false, collapsed = false) {
    if (title === "待领取" && items.length === 0) return "";
    const visible = collapsed ? [] : items;
    const body = collapsed ? "" : visible.length ? visible.map(row).join("") : `<p class="empty-state">${icon("check")}${esc(empty)}</p>`;
    return `<section class="list-section"><h3 class="section-title">${title} <span>${items.length}</span></h3>${body}</section>`;
  }

  function renderList(scene, stale) {
    const items = scene.items;
    const need = items.filter(i => i.group === "need");
    const pending = items.filter(i => i.group === "pending");
    const running = items.filter(i => i.group === "running");
    const later = items.filter(i => i.group === "later");
    return `<div class="popover-content ${stale ? "is-stale" : ""}">${section("需要你", need, "没有需要你处理的事项")}${section("待领取", pending, "")}${section("进行中", running, "没有正在执行的任务")}${section("稍后处理", later, "没有被搁置的事项", true, scene.laterCollapsed)}</div>`;
  }

  function renderPopover(id, scene, content, overlay = "") {
    const stale = !!scene.stale;
    return `<div class="popover-surface ${stale ? "is-stale" : ""}" data-scene="${esc(id)}">${toolbar(scene)}${banner(scene.connection && scene.connection.banner)}${content}${statusbar([])}${overlay}</div>`;
  }

  function fieldRow(field) {
    let value = "";
    switch (field.type) {
      case "source":
        value = `<span>${esc(field.value)}</span>${field.url ? button("open-original", "查看原始消息", "link") : ""}`;
        break;
      case "result":
        value = `${field.placeholder ? `<p class="muted">${esc(field.placeholder)}</p>` : ""}${field.summary ? `<p class="quote">${esc(field.summary)}</p>` : ""}${(field.artifacts || []).map(a => `<div class="artifact-line ${a.missing ? "missing" : ""}">${icon("file")}<span>${esc(a.name)}</span><span>${a.missing ? "成果文件缺失" : `${a.size} B`}</span></div>`).join("")}${field.missingMessage ? `<p class="field-error">${esc(field.missingMessage)}</p>` : ""}`;
        break;
      case "round":
        value = `<span>第 ${field.value} 轮</span>`;
        break;
      case "taskID":
        value = `<code>${esc(field.value)}</code>`;
        break;
      case "summary":
      case "rework":
        value = `<p class="quote">${esc(field.value)}</p>`;
        break;
      default:
        value = `<span>${esc(field.value)}</span>`;
    }
    return `<div class="detail-field"><span class="field-label">${esc(field.label)}</span><div class="field-value">${value}</div></div>`;
  }

  function detailActions(actions, agentName) {
    return `<div class="inline-actions">${(actions || []).map(a => button(a.action, a.label, "quiet", null, !!a.disabled, a.disabledReason ? `title="${esc(a.disabledReason)}"` : "")).join("")}</div>`;
  }

  function renderDetail(scene) {
    const d = scene.detail;
    const flow = d.flow ? `<ol class="flow" aria-label="闭环进度">${d.flow.map((state, i) => `<li class="${state}">${["来源", "执行", "成果", "验收"][i]}</li>`).join("")}</ol>` : "";
    const timeline = d.timeline && d.timeline.length ? `<h3 class="timeline-title">时间线</h3><ol class="timeline">${d.timeline.map(e => `<li><time>${esc(e.at)}</time><span>${esc(e.text)}</span></li>`).join("")}</ol>` : "";
    const bottom = d.secondary || d.primary ? `<footer class="detail-bottom">${d.secondary ? button(d.secondary.action, d.secondary.label, "normal") : ""}${d.primary ? button(d.primary.action, d.primary.label, "primary") : ""}</footer>` : "";
    const sheet = scene.snooze ? `<div class="sheet-scrim"><section class="sheet" role="dialog" aria-modal="true" aria-label="稍后提醒"><header class="sheet-header"><h2>${esc(scene.snooze.title)}</h2>${iconButton("close-sheet", "关闭", "x")}</header><div class="sheet-options">${scene.snooze.options.map(o => `<button class="sheet-option" type="button" data-demo-action="snooze"><span>${esc(o.title)}</span><time>${esc(o.time)}</time></button>`).join("")}</div></section></div>` : "";
    const content = `<div class="popover-content detail-scroll">${nav("事项详情")}<div class="detail-body"><h1 class="detail-title">${esc(d.title)}</h1><p class="detail-status"><span class="status-dot ${esc(d.dot)}"></span>${esc(d.statusText)}</p>${flow}<div class="detail-fields">${d.fields.map(fieldRow).join("")}</div>${timeline}${detailActions(d.inlineActions, d.agentName)}</div>${bottom}</div>`;
    return { content, overlay: sheet };
  }

  function sidebar(selected) {
    const sections = [["connectors", "连接器", "plug"], ["agents", "智能体接入", "terminal"], ["rules", "生成规则", "slider"], ["notifications", "通知", "bell"], ["privacy", "数据与隐私", "shield"]];
    return `<nav class="settings-sidebar" aria-label="设置分区">${sections.map(([id, title, symbol]) => `<button class="settings-section ${selected === id ? "selected" : ""}" type="button" data-demo-action="select-section" data-section="${id}" aria-current="${selected === id ? "page" : "false"}">${icon(symbol)}<span>${title}</span></button>`).join("")}</nav>`;
  }

  function settingsShell(id, scene, content) {
    return `<div class="settings-surface" data-scene="${esc(id)}">${sidebar(scene.selectedSection)}<main class="settings-main">${content}</main></div>`;
  }

  function agentIcon(clientName, letter, offline = false) {
    const asset = clientName && globalThis.DESIGN_AGENT_ICONS ? globalThis.DESIGN_AGENT_ICONS[clientName] : null;
    if (!asset) return "";
    return `<span class="letter-icon brand-icon agent-brand-icon ${offline ? "offline" : ""}" data-agent="${esc(clientName)}" aria-hidden="true"><img src="${asset.src}" alt=""></span>`;
  }

  function connectorIcon(item, offline = false) {
    const branded = item.clientName ? agentIcon(item.clientName, item.letter, offline) : "";
    if (branded) return branded;
    if (item.icon === "feishu" || item.type === "feishu") {
      return `<span class="letter-icon brand-icon ${offline ? "offline" : ""}" aria-hidden="true"><img src="../../app/Sources/LoopbackApp/Resources/Brand/Feishu.png" alt=""></span>`;
    }
    const letter = String(item.letter || "");
    return `<span class="letter-icon ${offline ? "offline" : ""} ${letter.length > 1 ? "multi-letter" : ""}" aria-hidden="true">${esc(letter)}</span>`;
  }

  function connectorItem(item, kind) {
    const unavailable = item.action === "unavailable" ? " unavailable" : "";
    return `<div class="connector-item ${item.status || ""}${unavailable}">${connectorIcon(item, item.dimmed === true || item.online === false)}<div class="connector-copy"><strong>${esc(item.name)}</strong><span>${esc(item.statusTitle ? item.statusTitle + " · " : "")}${esc(item.detail || item.description)}</span></div><span class="connector-spacer"></span>${button(item.action === "unavailable" ? "unavailable" : "manage", item.action === "unavailable" ? "即将支持" : item.action || "连接", item.action === "unavailable" ? "normal" : "quiet", null, item.action === "unavailable")}</div>`;
  }

  function renderConnectors(scene) {
    const g = scene.gallery;
    return `<div class="settings-page"><div class="gallery-header"><h1>连接应用</h1><span>${esc(g.summary)}</span></div><div class="gallery-search">${icon("search")}<input type="search" placeholder="搜索连接器" aria-label="搜索连接器"><div class="category-pills"><span>全部</span><span>执行者</span><span>消息来源</span><span>这台 Mac</span></div></div><h2 class="section-heading">已连接 <span>${g.connected.length}</span></h2><div class="settings-group">${g.connected.map(i => connectorItem(i)).join("")}</div><h2 class="section-heading">可添加 <span>${g.available.length}</span></h2><div class="settings-group">${g.available.length ? g.available.map(i => connectorItem(i)).join("") : `<p class="empty-state">没有可添加的连接器</p>`}</div><h2 class="section-heading">即将支持 <span>${g.comingSoon.length}</span></h2><div class="settings-group">${g.comingSoon.map(i => connectorItem(i)).join("")}</div></div>`;
  }

  function routeGraph(scene, interactive) {
    const height = Math.max(scene.routeSources.length, scene.routeAgents.length) * 40 + 40;
    const y = index => 60 + index * 40;
    const sourceIndex = id => scene.routeSources.findIndex(s => s.id === id);
    const agentIndex = id => scene.routeAgents.findIndex(a => a.id === id);
    const sourceX = 41.18;
    const agentX = 58.82;
    const bendX = 7.35;
    const wires = scene.routes.map(r => {
      const highlighted = scene.testHighlight && scene.testHighlight.active && scene.testHighlight.sourceId === r.sourceId && scene.testHighlight.clientIds.includes(r.clientId);
      return `<path class="route-wire ${highlighted ? "highlighted" : ""}" data-coordinate-mode="grid-user-units" d="M ${sourceX} ${y(sourceIndex(r.sourceId))} C ${sourceX + bendX} ${y(sourceIndex(r.sourceId))}, ${agentX - bendX} ${y(agentIndex(r.clientId))}, ${agentX} ${y(agentIndex(r.clientId))}"/>`;
    }).join("");
    const sources = scene.routeSources.map(s => `<div class="route-source-row ${scene.selectedSourceId === s.id ? "selected" : ""}">${connectorIcon(s)}<span class="route-name">${esc(s.name)}</span>${button("test-item", "发一条测试事项", "link")}<button class="route-port ${scene.selectedEndpoint === `source:${s.id}` ? "selected" : ""}" type="button" data-demo-action="route-port" data-route-endpoint="source:${s.id}" aria-pressed="${scene.selectedEndpoint === `source:${s.id}`}" aria-label="从 ${esc(s.name)} 拉线，到智能体"></button></div>`).join("");
    const agents = scene.routeAgents.map(a => `<div class="route-agent-row ${scene.selectedAgentId === a.id ? "selected" : ""} ${a.online ? "" : "offline"}"><button class="route-port ${scene.selectedEndpoint === `agent:${a.id}` ? "selected" : ""}" type="button" data-demo-action="route-port" data-route-endpoint="agent:${a.id}" aria-pressed="${scene.selectedEndpoint === `agent:${a.id}`}" aria-label="从来源拉线到 ${esc(a.name)}"></button><span class="route-agent-chip">${connectorIcon(a, !a.online)}<span class="route-name">${esc(a.name)}</span></span></div>`).join("");
    return `<section class="route-graph" aria-label="事件路由"><div class="route-wires" style="height:${height}px"><svg class="route-svg" width="100%" height="100%" viewBox="0 0 100 ${height}" data-wire-geometry="grid-user-units" data-coordinate-mode="grid-user-units" aria-hidden="true">${wires}</svg></div><div class="route-columns"><div class="route-column"><h3>来源</h3>${sources}</div><div class="route-spacer"></div><div class="route-column"><h3>智能体 <span>${scene.routeAgents.length}</span></h3>${agents}</div></div></section>`;
  }

  function agentStrip(scene) {
    const agent = scene.routeAgents.find(a => a.id === scene.selectedAgentId);
    if (!agent) return "";
    return `<section class="agent-strip" aria-label="智能体详情条"><div><strong>${esc(agent.name)}</strong><span>${esc(agent.statusLine)}</span></div>${button("view-tasks", "查看任务", "quiet")}${button("reissue", "重新发放凭据", "quiet")}${button("remove-agent", "移除记录", "danger")}</section>`;
  }

  function switchControl(item) {
    return `<label class="switch"><input type="checkbox" role="switch" aria-label="${esc(item.title)}" ${item.isOn ? "checked" : ""} ${item.enabled ? "" : "disabled"}><span class="switch-track" aria-hidden="true"><span class="switch-thumb"></span></span></label>`;
  }

  function serviceRow(service) {
    return `<section class="settings-block"><h2 class="section-heading">本地任务服务</h2><div class="settings-group"><div class="settings-row"><div><strong>接受新任务</strong>${service.subtitle ? `<span>${esc(service.subtitle)}</span>` : ""}</div><span class="service-status">${service.available && service.accepting ? "运行中" : service.statusText}</span>${switchControl({title: "接受新任务", isOn: service.accepting, enabled: service.available})}</div></div></section>`;
  }

  function skillRow(skill) {
    return `<section class="settings-block"><h2 class="section-heading">接入 Skill</h2><div class="settings-group skill-row"><div>${icon("file")}<strong>${esc(skill.title)}</strong><span>${esc(skill.subtitle)}</span><code>${esc(skill.cliPath)}</code><small>${esc(skill.trustBoundary)}</small></div>${button("copy-skill", "复制 Skill", "quiet")}</div></section>`;
  }

  function pendingApprovals(rows) {
    if (!rows.length) return "";
    return `<section class="settings-block"><h2 class="section-heading">待批准 <span>${rows.length}</span></h2><div class="settings-group">${rows.map(row => `<div class="approval-row">${connectorIcon({ letter: row.name.slice(0, 1).toUpperCase() })}<div><strong>${esc(row.name)}</strong><span>${esc(row.metaLine)}</span>${row.similarHint ? `<span class="field-error">${esc(row.similarHint)}</span>` : ""}</div><span class="connector-spacer"></span>${button("reject-client", "拒绝", "normal")}${button("approve-client", "同意", "primary")}</div>`).join("")}</div></section>`;
  }

  function switchRow(item) {
    const control = item.control === "dndTimes" ? `<span class="inline-time">${esc(item.from)}</span><span>至</span><span class="inline-time">${esc(item.to)}</span>` : item.control === "digestFrequency" ? `<select aria-label="摘要频率"><option>每天 18:00</option><option>每小时</option></select>` : "";
    return `<div class="settings-row"><div><strong>${esc(item.title)}</strong>${item.subtitle ? `<span>${esc(item.subtitle)}</span>` : ""}</div>${control}${switchControl(item)}</div>`;
  }

  function renderAgents(scene, routingOnly) {
    if (routingOnly) return `<div class="settings-page routing-page"><h1>事件路由</h1>${routeGraph(scene, true)}${agentStrip(scene)}</div>`;
    return `<div class="settings-page"><h1>智能体接入</h1>${pendingApprovals(scene.pendingApprovals)}<section class="settings-block"><h2 class="section-heading">事件路由</h2><div class="settings-group">${routeGraph(scene, false)}</div></section>${scene.selectedAgentId ? agentStrip(scene) : ""}${serviceRow(scene.service)}${skillRow(scene.skill)}</div>`;
  }

  function renderNotifications(scene) {
    return `<div class="settings-page"><h1>通知</h1><section class="settings-block"><h2 class="section-heading">事件提醒</h2><div class="settings-group">${scene.events.map(switchRow).join("")}</div></section><section class="settings-block"><h2 class="section-heading">时间与频率</h2><div class="settings-group">${scene.schedule.map(switchRow).join("")}</div></section></div>`;
  }

  function layoutRouteWires(rootElement, sceneId) {
    const graph = rootElement.querySelector(".route-graph");
    if (!graph) return;
    const svg = graph.querySelector(".route-svg");
    const container = graph.querySelector(".route-wires");
    if (!svg || !container) return;
    const rect = container.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    svg.setAttribute("viewBox", `0 0 ${rect.width} ${rect.height}`);
    svg.setAttribute("data-coordinate-mode", "dom-rect-pixels");
    svg.setAttribute("data-wire-geometry", "dom-rect-pixels");
    svg.setAttribute("width", rect.width);
    svg.setAttribute("height", rect.height);
    svg.removeAttribute("preserveAspectRatio");
    const center = element => {
      const box = element.getBoundingClientRect();
      return { x: box.left + box.width / 2 - rect.left, y: box.top + box.height / 2 - rect.top };
    };
    const sourcePorts = new Map(Array.from(graph.querySelectorAll('[data-route-endpoint^="source:"]')).map(element => [element.dataset.routeEndpoint.slice(7), center(element)]));
    const agentPorts = new Map(Array.from(graph.querySelectorAll('[data-route-endpoint^="agent:"]')).map(element => [element.dataset.routeEndpoint.slice(6), center(element)]));
    svg.innerHTML = STATES.scenes[sceneId].routes.map(route => {
      const from = sourcePorts.get(route.sourceId);
      const to = agentPorts.get(route.clientId);
      if (!from || !to) return "";
      const highlighted = sceneId === "settings-agents-routing" && STATES.scenes[sceneId].testHighlight.active && STATES.scenes[sceneId].testHighlight.sourceId === route.sourceId && STATES.scenes[sceneId].testHighlight.clientIds.includes(route.clientId);
      return `<path class="route-wire ${highlighted ? "highlighted" : ""}" data-coordinate-mode="dom-rect-pixels" d="M ${from.x} ${from.y} C ${from.x + 40} ${from.y}, ${to.x - 40} ${to.y}, ${to.x} ${to.y}"/>`;
    }).join("");
  }

  function renderScene(id) {
    const meta = SCENE_META[id];
    const scene = STATES.scenes[id];
    if (!meta || !scene) throw new Error(`Unknown design scene: ${id}`);
    let body;
    switch (id) {
      case "popover-list":
        body = renderPopover(id, scene, renderList(scene, false));
        break;
      case "popover-detail-awaiting-review":
      case "popover-detail-rework":
      case "popover-detail-third-party-unassigned":
      case "popover-detail-artifact-missing": {
        const rendered = renderDetail(scene);
        body = renderPopover(id, scene, rendered.content, rendered.overlay);
        break;
      }
      case "popover-sheet-snooze": {
        const rendered = renderDetail(scene);
        body = renderPopover(id, scene, rendered.content, rendered.overlay);
        break;
      }
      case "settings-connectors":
        body = settingsShell(id, scene, renderConnectors(scene));
        break;
      case "settings-agents":
        body = settingsShell(id, scene, renderAgents(scene, false));
        break;
      case "settings-agents-routing":
        body = settingsShell(id, scene, renderAgents(scene, true));
        break;
      case "settings-notifications":
        body = settingsShell(id, scene, renderNotifications(scene));
        break;
      case "popover-list-executor-offline":
        body = renderPopover(id, scene, renderList(scene, false));
        break;
      case "popover-list-connection-not-running":
        body = renderPopover(id, scene, renderList(scene, true));
        break;
      default:
        throw new Error(`No renderer for design scene: ${id}`);
    }
    return `<div class="scene-content ${meta.viewport}" data-scene-root="${esc(id)}">${body}</div>`;
  }

  function mount(rootElement, pickerElement) {
    const params = new URLSearchParams(location.search);
    document.body.classList.toggle("capture", params.has("scene"));
    let current = params.get("scene") || location.hash.slice(1) || "popover-list";
    const show = id => {
      if (!SCENE_META[id]) id = "popover-list";
      current = id;
      rootElement.innerHTML = renderScene(id);
      rootElement.className = `scene-content ${SCENE_META[id].viewport}`;
      if (id === "popover-detail-rework" || id === "popover-detail-third-party-unassigned") {
        const detailBody = rootElement.querySelector(".detail-body");
        if (detailBody) detailBody.scrollTop = detailBody.scrollHeight;
      }
      layoutRouteWires(rootElement, id);
      pickerElement.value = id;
      document.title = `Loopback · ${SCENE_META[id].title}`;
      history.replaceState(null, "", `?scene=${encodeURIComponent(id)}`);
    };
    pickerElement.innerHTML = Object.entries(SCENE_META).map(([id, meta]) => `<option value="${id}">${esc(meta.title)}</option>`).join("");
    pickerElement.addEventListener("change", () => show(pickerElement.value));
    rootElement.addEventListener("click", event => {
      const target = event.target.closest("[data-demo-action]");
      if (!target || target.disabled) return;
      const action = target.dataset.demoAction;
      if (action === "route-port") {
        const scene = STATES.scenes["settings-agents-routing"];
        const endpoint = target.dataset.routeEndpoint;
        scene.selectedEndpoint = scene.selectedEndpoint === endpoint ? null : endpoint;
        if (endpoint.startsWith("source:")) scene.selectedSourceId = endpoint.slice(7);
        if (endpoint.startsWith("agent:")) scene.selectedAgentId = endpoint.slice(6);
        show(current);
        return;
      }
      if (action === "toggle-later") {
        const scene = STATES.scenes[current];
        scene.laterCollapsed = !scene.laterCollapsed;
        show(current);
        return;
      }
      let message = rootElement.querySelector("#demo-message");
      if (!message) {
        message = document.createElement("p");
        message.id = "demo-message";
        message.className = "demo-message";
        message.setAttribute("role", "status");
        rootElement.appendChild(message);
      }
      message.textContent = "设计快照：该操作仅用于审阅，未连接回环服务。";
    });
    window.__scene = show;
    window.addEventListener("resize", () => layoutRouteWires(rootElement, current));
    show(current);
  }

  if (typeof document !== "undefined") {
    document.addEventListener("DOMContentLoaded", () => {
      mount(document.getElementById("scene-root"), document.getElementById("scene-picker"));
    });
  }

  return { SCENE_META, STATES, renderScene };
});
