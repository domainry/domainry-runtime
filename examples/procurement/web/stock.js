"use strict";

// The optional trade bundle shares the procurement shell and authenticated
// HTTP client. No role or business decision is accepted from the URL.
class StockDesk {
  static accounts = [
    ["keeper", "仓管员", "收货与退货"],
    ["clerk", "销售员", "预占与出库"],
    ["auditor", "对账员", "核对成本和流水"],
  ];
  static reasons = {
    "stock.purchase_not_approved": "采购单尚未审批通过",
    "stock.supply_mismatch": "采购明细与库存物料或固定单价不符",
    "stock.return_exceeds_shipment": "退货超过原单可退数量",
    "stock.not_shipped": "这笔销售尚未确认出库",
    "stock.invalid": "请核对单号与数量",
    "stock.insufficient": "可用库存不足",
    "stock.request_conflict": "该业务单号已用于其他操作",
    "stock.unavailable": "销售单不存在或不属于当前账号",
    "stock.already_settled": "预占已经结束",
    "stock.expired": "预占已到期",
    "stock.inconsistent": "库存与流水或账本不一致，请暂停操作并核对",
  };
  static labels = {
    register: "建立库存卡", receive: "采购收货", reserve: "库存预占", confirm: "确认出库",
    release: "释放预占", return: "销售退货", reconcile: "库存对账",
  };
  static states = {held: "预占", consumed: "销售出库", released: "释放", expired: "过期", received: "采购收货", returned: "销售退货"};

  constructor(auth) {
    this.auth = auth;
    this.role = auth.default_role;
    this.receiving = this.role === "keeper";
    this.filter = "approved";
    this.page = 1;
    this.historyPage = 1;
  }

  intro() {
    const [title, hint, steps] = {
      keeper: ["仓库作业", "按已审批的明细收货，或按原销售单退回实物。",
        "新物料先建零库存卡，再整行收货。销售确认出库后，在销售退货中选择原单并填写实退数量。"],
      clerk: ["销售出库", "先预占，再由同一账号确认出库或释放。预占有效期为一小时。",
        "记录销售单号。离开页面后，可选择同一物料并填回原单号继续确认或释放。每笔新销售使用新单号。"],
      auditor: ["库存对账", "核对每种物料的采购来源、可用量、冻结量和净出库成本。",
        "选择库存卡并执行对账。对账覆盖所有历史流水，流水列表可以翻页。变更后请重新对账。"],
    }[this.role];
    $("#title").textContent = title;
    $("#hint").textContent = hint;
    $("#steps").innerHTML = `<p>${steps}</p><p>固定单价，人民币计价。单号用字母或数字开头，可包含点、短横线、下划线和冒号。</p>`;
  }

  get(path) { return request("records/" + path, undefined, this.auth); }

  listOf(object, filters, page = 1, size = 12) {
    const params = new URLSearchParams({page, page_size: size, sort: "-created_at"});
    if (filters) params.set("filters", JSON.stringify(filters));
    return this.get(object + "?" + params);
  }

  async read(id) {
    this.audit = null;
    const object = this.receiving ? "purchase" : "stock";
    this.list = await this.listOf(object, this.receiving && this.filter ? {status: this.filter} : null, this.page);
    const target = id || this.list.items[0]?.record_id;
    this.order = null;
    if (!target) return;
    const path = object + "/items/" + encodeURIComponent(target);
    this.order = await this.get(path);
    if (this.receiving) {
      const lines = await this.get(path + "/related/purchase_line?page_size=100");
      this.lines = lines.items;
      this.cards = new Map();
      for (const {data} of this.lines) {
        const matches = await this.listOf("stock", {sku: data.sku}, 1, 2);
        const card = matches.items.find(row => row.data.sku === data.sku);
        if (card) this.cards.set(data.sku, card);
      }
    } else if (this.role === "keeper") {
      this.history = await this.listOf("stock_hold", {stock: target, state: "consumed"}, this.historyPage);
    } else if (this.role === "auditor") {
      this.history = await this.listOf("stock_move", {stock: target}, this.historyPage);
    }
  }

  pager(list, page, prefix) {
    if (page === 1 && !list.has_next) return "";
    return `<div class="pager"><button data-act="${prefix}prev" ${page === 1 ? "disabled" : ""}>上一页</button>
      第 ${page} 页<button data-act="${prefix}next" ${!list.has_next ? "disabled" : ""}>下一页</button></div>`;
  }

  catalogue() {
    if (this.receiving) return directory(this);
    return `<aside><div class="listHead"><b>共 ${this.list.total} 种物料</b><small>可用数量</small></div>
      <div class="items">${this.list.items.map(r => `<button class="item" data-act="select" data-id="${esc(r.record_id)}"
        aria-current="${this.order?.record_id === r.record_id}"><span><b>${esc(r.data.sku)}</b>${r.data.available} 件</span>
        <span><small>${esc(short(r.record_id))}</small><small>单价 ${money(r.data.unit_cents)}</small></span></button>`).join("")}</div>
      ${this.pager(this.list, this.page, "")}</aside>`;
  }

  receivingPanel() {
    const {data, record_id: id} = this.order;
    const allowed = data.status === "approved";
    return `<div class="row"><small>采购单 ${esc(short(id))}</small>${tag(data.status)}</div>
      <h2 class="supplier">${esc(data.supplier)}</h2>
      <p>${allowed ? "按采购明细整行收货。重复提交同一行不会重复入库。" : "审批通过后才能建卡或收货。验证按钮会提交一次真实请求。"}</p>
      <h3>采购明细 · ${this.lines.length} 行</h3>
      ${this.lines.map(line => {
        const item = line.data;
        const card = this.cards.get(item.sku)?.data;
        const mismatch = card && card.unit_cents !== item.unit_cents;
        const op = card ? "receive" : "register";
        const button = card ? "确认收货" : "建立库存卡";
        return `<div class="entry" data-line="${esc(line.record_id)}"><div><b>${esc(item.sku)}</b>
          <p>${item.quantity} 件 × ${money(item.unit_cents)}　合计 ${money(item.quantity * item.unit_cents)}</p>
          <small>${card ? `当前可用 ${card.available} 件 · 累计收货 ${card.received} 件` : "尚未建卡 · 首次建卡不增加数量"}</small>
          ${mismatch ? `<p class="warning">库存固定单价 ${money(card.unit_cents)}，本行单价不符</p>` : ""}</div>
          <button class="${allowed ? "primary" : "negative"}" data-act="${op}" data-line="${esc(line.record_id)}" ${mismatch ? "disabled" : ""}>
          ${allowed ? button : "验证审批前被拒"}</button></div>`;
      }).join("")}`;
  }

  salePanel() {
    return `<h3>销售单</h3><form id="stock-form"><div class="stock-controls">
      <label>销售单号<input name="sale" required maxlength="64" autocomplete="off" value="${esc(this.sale || this.number("S"))}"></label>
      <label>预占数量<input name="qty" inputmode="numeric" value="${this.qty || 1}"></label></div>
      <div class="actions"><button type="submit" value="reserve" class="primary">预占库存</button>
      <button type="submit" value="confirm">确认出库</button><button type="submit" value="release">释放预占</button>
      <button type="button" data-act="new-sale">下一张销售单</button></div></form>
      <h3>权限检查</h3><p>销售员无权对账，验证按钮会提交一次真实请求。</p>
      <button class="negative" data-act="deny-audit">验证越权对账被拒</button>`;
  }

  returnPanel() {
    const shipments = this.history.items;
    const open = shipments.filter(r => r.data.returned < r.data.quantity);
    const options = open.map(({data: h}) =>
      `<option value="${esc(h.request_no)}" ${this.sale === h.request_no ? "selected" : ""}>${esc(h.request_no)} · 可退 ${h.quantity - h.returned} 件</option>`);
    return `<h3>按原单退货</h3>${options.length ? `<form id="stock-form">
      <label>销售单<select name="sale">${options.join("")}</select></label><div class="stock-controls">
      <label>退货单号<input name="returnNo" maxlength="64" required autocomplete="off" value="${esc(this.returnNo || this.number("R"))}"></label>
      <label>实退数量<input name="qty" value="${this.qty || 1}" required inputmode="numeric"></label></div>
      <div class="actions"><button type="submit" value="return" class="primary">确认退货</button></div></form>` :
      "<p>本页暂无可退商品。请核对销售员是否已确认出库。</p>"}
      <h3>已出库 · ${this.history.total} 单</h3>${shipments.map(({data: h}) =>
        `<div class="entry"><div>${esc(h.request_no)}</div><span>出库 ${h.quantity} 件 · 已退 ${h.returned} 件 · 可退 ${h.quantity - h.returned} 件</span></div>`
      ).join("")}${this.pager(this.history, this.historyPage, "history-")}`;
  }

  auditPanel() {
    const a = this.audit;
    return `<div class="row"><h3>数量与成本</h3><button class="primary" data-act="reconcile">执行对账</button></div>
      ${a ? `<div class="entry"><b>收货金额</b><span>¥${esc(a.received_value || "0.00")}</span></div>
        <div class="entry"><b>冻结金额</b><span>¥${esc(a.held_value)}</span></div>
        <div class="entry"><b>净出库成本</b><span>¥${esc(a.consumed_value)}</span></div>
        <p>累计退货 ${a.returned} 件 · ${a.reservations} 张预占单 · ${a.movements} 条流水</p>` :
        "<p>执行对账后显示账本核对结果。</p>"}
      <h3>库存流水 · ${this.history.total} 条</h3>
      ${this.history.items.map(({data: m}) => `<div class="entry"><div>
        <b>${esc(StockDesk.states[m.state])} · ${m.quantity} 件</b>
        <small>${esc(when(m.business_at))} · ${esc(m.request_no)}</small>
        <details><summary>查看凭据</summary>${m.source_id ? "来源 " + esc(m.source_id) + "<br>" : ""}
        分录 ${esc(m.entry)}${m.cost_entry ? "<br>成本分录 " + esc(m.cost_entry) : ""}</details></div></div>`).join("")}
      ${this.pager(this.history, this.historyPage, "history-")}`;
  }

  panel() {
    if (!this.order) return this.receiving ? "<h2>没有匹配的采购单</h2><p>请切换筛选条件，或由采购员建单并完成审批。</p>" :
      "<h2>还没有库存卡</h2><p>请由仓管员从采购明细建卡收货。</p>";
    if (this.receiving) return this.receivingPanel();
    const s = this.order.data;
    return `<div class="row"><small>物料 · ${esc(short(this.order.record_id))}</small><small>固定单价 ${money(s.unit_cents)}</small></div>
      <h2 class="supplier">${esc(s.sku)}</h2><p>累计收货 ${s.received} 件</p>
      <div class="stock-numbers">${[["可用", s.available], ["冻结", s.held], ["净出库", s.consumed]].map(([label, qty]) =>
        `<div><small>${label}（件）</small><b>${qty}</b></div>`).join("")}</div>
      ${this.role === "clerk" ? this.salePanel() : this.role === "keeper" ? this.returnPanel() : this.auditPanel()}`;
  }

  render() {
    $("#surface").innerHTML = (this.role === "keeper" ? `<nav class="trade-tabs" aria-label="仓库操作">
      <button data-act="inbound" aria-pressed="${this.receiving}">采购收货</button>
      <button data-act="outbound" aria-pressed="${!this.receiving}">销售退货</button></nav>` : "") +
      `<div class="split">${this.catalogue()}<article id="detail" class="stock-detail">${this.panel()}</article></div>`;
  }

  number(kind) { return kind + "-" + crypto.randomUUID().slice(0, 12).toUpperCase(); }

  operate(button) {
    const {act, id, line} = button.dataset;
    switch (act) {
      case "refresh": return reload(this.order?.record_id);
      case "retry": return this.execute(this.receipt);
      case "new-sale":
        this.qty = this.sale = null;
        $("#notice").replaceChildren();
        this.render();
        return;
      case "receive": case "register": {
        const item = this.lines.find(r => r.record_id === line).data;
        return this.run(act, {purchase_id: this.order.record_id, line_id: line}, item);
      }
      case "reconcile": case "deny-audit": return this.run("reconcile", {});
      case "history-next": case "history-prev":
        this.historyPage += act === "history-next" ? 1 : -1;
        this.qty = this.returnNo = this.sale = null;
        return reload(this.order.record_id);
      case "next": case "prev": this.page += act === "next" ? 1 : -1; break;
      case "inbound": case "outbound":
        this.receiving = act === "inbound";
        this.page = 1;
        break;
      case "select": break;
      default: return;
    }
    this.qty = this.returnNo = this.sale = null;
    this.historyPage = 1;
    return reload(id);
  }

  submit(button, fields) {
    const action = button.value;
    const data = {request_no: fields.get("sale").trim()};
    if (action === "reserve" || action === "return") {
      const value = fields.get("qty").trim();
      if (!/^[1-9][0-9]*$/.test(value) || !Number.isSafeInteger(Number(value))) {
        return report("数量无效", "请输入正整数。", false);
      }
      data.quantity = Number(value);
    }
    if (action === "reserve") data.ttl_seconds = 3600;
    if (action === "return") data.return_no = fields.get("returnNo").trim();
    const valid = value => /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$/.test(value);
    if (!valid(data.request_no) || (action === "return" && !valid(data.return_no))) {
      return report("单号无效", "请使用以字母或数字开头的业务单号。", false);
    }
    this.sale = data.request_no;
    return this.run(action, data);
  }

  run(action, data, item) {
    const card = item ? this.cards.get(item.sku) : this.order;
    const deny = item && this.order.data.status !== "approved" ? "stock.purchase_not_approved" :
      action === "reconcile" && this.role === "clerk" ? "auth.permission_denied" : null;
    return this.execute({action, data, item, deny, id: card?.record_id, before: card?.data,
      selected: this.order.record_id, key: crypto.randomUUID()});
  }

  async execute(cmd) {
    this.receipt = cmd;
    const {action, id, key, data, item, before, deny} = cmd;
    const path = id ? "stock/items/" + encodeURIComponent(id) : "stock";
    let response, error;
    try {
      response = await request("records/" + path + "/actions/stock." + action, {data}, this.auth, key);
    } catch (e) {
      if (e.status === 401) throw e;
      if (!(e instanceof APIError) || e.status >= 500) {
        lockForRetry(true);
        report("结果未知，请用原请求重试", "操作可能已经生效，请勿重复提交。", false, true);
        return;
      }
      error = e;
    }
    try {
      await this.read(cmd.selected);
    } catch (e) {
      if (e.status === 401) throw e;
      $("#surface").replaceChildren();
      lockForRetry(true);
      report("已收到回执，未能回读库存", "请用原请求重试核对。", false, true);
      return;
    }
    lockForRetry(false);
    const current = item ? this.cards.get(item.sku) : this.order;
    const now = current?.data;
    const out = response?.output;
    if (action === "return") {
      this.returnNo = error ? data.return_no : null;
      this.qty = error ? data.quantity : null;
    } else if (data.request_no) {
      this.qty = out?.quantity || data.quantity || this.qty;
    }
    const auditMatches = out && action === "reconcile" && !deny &&
      ["received", "available", "held", "consumed"].every(field => out[field] === now[field]) &&
      out.movements === this.history.total;
    if (auditMatches) this.audit = out;
    this.render();
    const facts = now ? `可用 ${now.available} 件 · 冻结 ${now.held} 件 · 净出库 ${now.consumed} 件` : "尚未建立库存卡";
    const proof = `<details><summary>查看请求编号</summary>stock.${action} · ${esc(key)}
      ${error ? `<br>HTTP ${error.status} · ${esc(error.code)} · ${esc(error.requestID)}` : ""}
      ${out?.entry ? "<br>分录 " + esc(out.entry) : ""}</details>`;
    if (deny) {
      const unchanged = ["received", "available", "held", "consumed"].every(k => before?.[k] === now?.[k]) && id === current?.record_id;
      const correct = unchanged && error?.code === deny && error.status === (item ? 409 : 403);
      return report(correct ? "已按预期拒绝" : "结果与预期不符",
        `${esc(error?.message || "操作意外成功")} · ${unchanged ? "库存未变" : "请检查库存"}${proof}`, correct);
    }
    if (error) return report(error.message, facts + proof, false);
    const replay = response.message === "backend.action.idempotent_replay";
    let match = !!now;
    if (action === "register") match &&= out.id === current.record_id && now.received === 0 && now.available === 0;
    if (action === "receive") match &&= !!out.entry && out.quantity === item.quantity &&
      [0, item.quantity].includes(now.received - before.received);
    if (action === "reserve") match &&= out.state === "held" && out.quantity === data.quantity;
    if (action === "confirm") match &&= out.state === "consumed";
    if (action === "release") match &&= out.state === "released";
    if (action === "return") match &&= !!out.entry && out.quantity === data.quantity;
    if (action === "reconcile") match &&= auditMatches;
    if (cmd.first) match &&= replay && JSON.stringify(out) === JSON.stringify(cmd.first);
    else cmd.first = out;
    const reused = action === "receive" && now && now.received === before.received;
    const title = !match ? "当前库存与操作回执不符" : replay ? "已重放原请求" : reused ? "本行已收货，未重复入库" : StockDesk.labels[action] + "成功";
    report(title, `${data.request_no ? "销售单 " + esc(data.request_no) + " · " : ""}${facts}${proof}`, match, true);
  }
}
