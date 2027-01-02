"use strict";

const accounts = [
  ["buyer", "采购员", "建单与提交"],
  ["reviewer", "复核员", "复核小额采购"],
  ["manager", "采购经理", "审批超额采购"],
  ["lead", "兼任经理", "验证本人禁批", "buyer_manager"],
  ["viewer", "查阅人", "核对字段与只读权"],
  ["rules", "规则管理员", "发布审批门槛", "rule_admin"],
];
const tradeEnabled = typeof StockDesk !== "undefined";
if (tradeEnabled) {
  document.body.classList.add("trade-login");
  document.title = "采购验收 · 进销存 · Domainry";
  document.querySelector(".brand span").textContent = "进销存验收";
  document.querySelector(".intro h1").textContent = "从采购到出库";
  document.querySelector(".intro p").textContent = "用同一笔采购核对审批、收货、销售退货和成本流水。";
  document.querySelector(".intro ol").insertAdjacentHTML("beforeend", "<li>仓管员收货，销售员出库，再由仓管员退货、对账员核账。</li>");
  accounts.push(...StockDesk.accounts);
}
const statuses = {draft: "草稿", pending_review: "待复核", pending_manager: "待经理审批", approved: "已通过"};
const actions = {open_draft: "新建草稿", amend_draft: "修改明细", submit: "提交审批", review: "复核通过", approve: "经理通过", publish_rule: "发布门槛"};
const reasons = {
  "auth.permission_denied": "该账号没有操作权限",
  "backend.action.permission_denied": "该角色没有操作权限",
  "purchase.wrong_approver": "审批岗位与该单的审批路径不符",
  "purchase.self_approval": "申请人不能审批自己的单据",
  "purchase.not_applicant": "只有申请人可以提交这张单据",
  "purchase.rule_conflict": "门槛已更新，旧版本不能再次发布",
  "purchase.revision_conflict": "单据已变更，请重新确认",
  "purchase.rule_missing": "请先用规则管理员发布门槛",
  "purchase.duplicate_sku": "物料编码不能重复",
  "purchase.invalid_line_reference": "明细已变化，请核对最新草稿",
  "purchase.not_draft": "采购单已不在草稿状态，无法修改明细",
  "purchase.no_change": "新旧门槛相同，未发布新版本",
  "purchase.invalid_line": "请检查物料、单价和数量",
  "purchase.invalid_quote": "请核对报价单的供应商和文件状态",
  "backend.upload.scan_not_clean": "报价单未通过扫描，无法使用",
  "backend.upload.mime_type_denied": "请使用 PDF 或纯文本报价单",
  "backend.upload.permission_denied": "当前账号无法访问这份报价单",
  ...(tradeEnabled ? StockDesk.reasons : {}),
};
const $ = selector => document.querySelector(selector);
const esc = s => String(s ?? "").replace(/[&<>"']/g, c =>
  ({"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"})[c]);
const short = id => "#" + id.slice(-8).toUpperCase();
const when = value => new Date(value).toLocaleString("zh-CN", {hour12: false});
const tag = status => `<span class="tag ${esc(status)}">${esc(statuses[status] || status)}</span>`;
const route = (amount, limit) => amount > limit ? "pending_manager" : "pending_review";
const decimal = n => Math.trunc(n / 100) + "." + String(n % 100).padStart(2, "0");
const money = n => "¥" + decimal(n).replace(/\B(?=(\d{3})+\.)/g, ",");
function cents(value) {
  if (!/^\d+(?:\.\d{1,2})?$/.test(value)) return NaN;
  const [whole, part = ""] = value.split(".");
  const result = Number(whole + part.padEnd(2, "0"));
  return Number.isSafeInteger(result) && result > 0 ? result : NaN;
}

class APIError extends Error {
  constructor(status, body) {
    super(reasons[body.code] || "请求未完成，请检查后重试");
    this.status = status;
    this.code = body.code;
    this.requestID = body.request_id;
  }
}

async function request(path, body, session, key, download = false) {
  const headers = {Accept: "application/json"};
  if (session) {
    headers.Authorization = "Bearer " + session.access_token;
    headers["X-Tenant-ID"] = session.tenant_id;
  }
  if (key) headers["Idempotency-Key"] = key;
  const multipart = body instanceof FormData;
  if (download) headers.Accept = "*/*";
  if (body && !multipart) headers["Content-Type"] = "application/json";
  const response = await fetch("/api/" + path, {
    method: body ? "POST" : "GET", headers, body: multipart ? body : JSON.stringify(body),
    cache: "no-store", signal: AbortSignal.timeout(15000),
  });
  if (download && response.ok) return response.blob();
  const raw = await response.text();
  const value = raw ? JSON.parse(raw) : {};
  if (!response.ok) throw new APIError(response.status, value);
  if (key) return {...value, replayed: response.headers.get("Idempotency-Replayed") === "true"};
  return value;
}

async function digest(blob) {
  const hash = await crypto.subtle.digest("SHA-256", await blob.arrayBuffer());
  return Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, "0")).join("");
}

// Keep the upload, scan evidence and quote key with this one draft until the
// server acknowledges the quote. A lost write response reuses the same input.
class SupplierQuote {
  constructor(file) {
    this.file = file;
    this.key = crypto.randomUUID();
  }

  async bind(auth, supplier) {
    if (!this.upload) {
      const form = new FormData();
      form.set("file", this.file);
      this.upload = await request("uploads?object_key=purchase_quote&field_key=document", form, auth);
    }
    const {file_id, filename, size, content_type, content_sha256} = this.upload;
    if (!file_id || size !== this.file.size || content_sha256 !== await digest(this.file)) {
      throw new APIError(400, {code: "purchase.invalid_quote"});
    }
    if (!this.document) {
      const deadline = Date.now() + 12000;
      while (Date.now() < deadline) {
        const scan = await request("uploads/" + encodeURIComponent(file_id) + "/scan", undefined, auth);
        if (scan.status === "pending") {
          await new Promise(resolve => setTimeout(resolve, 300));
          continue;
        }
        if (scan.status !== "clean" || scan.artifact_id !== file_id || scan.content_sha256 !== content_sha256 || !scan.scan_receipt) {
          throw new APIError(400, {code: "backend.upload.scan_not_clean"});
        }
        this.document = {file_id, filename, size, content_type, content_sha256, scan_receipt: scan.scan_receipt};
        break;
      }
      if (!this.document) throw new Error("scan timeout");
    }
    const quote = await request("records/purchase_quote", {data: {supplier, document: this.document}}, auth, this.key);
    if (!quote.record_id || quote.data?.document?.file_id !== file_id || quote.data.supplier !== supplier) {
      throw new Error("quote response mismatch");
    }
    return quote.record_id;
  }
}

// Identify existing lines by record ID. Neither their display order nor their
// editable SKU is stable enough to identify a replacement or a removal.
class DraftLines {
  constructor(rows) {
    this.rows = rows;
    this.total = rows.reduce((sum, {item}) => sum + item.quantity * item.unit_cents, 0);
  }

  static same(a, b) {
    return a && a.sku === b.sku && a.quantity === b.quantity && a.unit_cents === b.unit_cents;
  }

  changes(original) {
    const remaining = new Map(original.map(line => [line.id, line]));
    const add = [], replace = [];
    for (const {id, item} of this.rows) {
      if (!id) {
        add.push(item);
        continue;
      }
      if (!remaining.has(id)) throw new APIError(400, {code: "purchase.invalid_line_reference"});
      if (!DraftLines.same(remaining.get(id), item)) replace.push({id, item});
      remaining.delete(id);
    }
    return {add, replace, remove: [...remaining.keys()]};
  }

  matches(receipt, lines) {
    const current = new Map(lines.map(line => [line.id, line]));
    const added = receipt.added_ids || [];
    let next = 0;
    if (receipt.line_count !== this.rows.length || lines.length !== this.rows.length ||
        receipt.total_cents !== this.total || current.size !== lines.length) return false;
    for (const {id, item} of this.rows) {
      const key = id || added[next++];
      if (!key || !DraftLines.same(current.get(key), item)) return false;
      current.delete(key);
    }
    return next === added.length;
  }
}

// A submission receipt can be read after another person has already approved
// the order. Check the exact transition and its successor against the journal.
class ApprovalTrail {
  constructor(order, history) {
    this.order = order;
    this.history = history;
  }

  matches(cmd, out, actor, rule) {
    const {id, before, action, data} = cmd;
    if (!rule || !Number.isSafeInteger(rule.limit_cents) || rule.limit_cents < 1 ||
        !this.history || !this.order || this.order.record_id !== id || out.id !== id ||
        out.revision !== data.revision + 1 || data.revision !== before.revision) return false;
    const current = this.order.data;
    const submitting = action === "submit";
    const lane = route(before.total_cents, rule.limit_cents);
    if (current.applicant !== before.applicant || current.total_cents !== before.total_cents ||
        current.limit_cents !== rule.limit_cents || current.rule_version !== rule.rule_version ||
        out.rule_version !== rule.rule_version || out.status !== (submitting ? lane : "approved")) return false;
    if (submitting) {
      if (before.status !== "draft" || actor !== before.applicant || !cmd.rule ||
          rule.rule_version < cmd.rule.rule_version ||
          (rule.rule_version === cmd.rule.rule_version && rule.limit_cents !== cmd.rule.limit_cents)) return false;
    } else if (before.status !== lane || action !== (lane === "pending_review" ? "review" : "approve")) {
      return false;
    }
    const [submission, approval] = this.history;
    if (!submission || submission.purchase !== id || submission.actor !== before.applicant ||
        submission.before_status !== "draft" || submission.after_status !== lane ||
        submission.revision !== (submitting ? out.revision : data.revision)) return false;
    if (this.history.length === 1) {
      return submitting && current.revision === out.revision && current.status === lane;
    }
    return this.history.length === 2 && approval.purchase === id && !!approval.actor &&
      approval.actor !== before.applicant && (submitting || approval.actor === actor) &&
      approval.before_status === lane && approval.after_status === "approved" &&
      approval.revision === submission.revision + 1 && current.revision === approval.revision &&
      current.status === "approved";
  }
}

class Desk {
  constructor(auth) {
    this.auth = auth;
    this.page = 1;
    this.filter = "";
    this.rule = null;
    this.order = null;
    this.receipt = null;
  }
  can(permission) { return this.auth.permissions.includes(permission); }
  get publishing() { return this.can("purchase.publish_rule"); }
  get viewer() { return this.auth.default_role === "viewer"; }
  get mine() { return this.order?.data.applicant === this.auth.user.user_id; }
  get(path) { return request("records/" + path, undefined, this.auth); }

  async ruleAt(version) {
    if (!this.rule || !Number.isSafeInteger(version) || version < 1 || version > this.rule.rule_version) return;
    const recent = this.rules.find(rule => rule.rule_version === version);
    if (recent || version >= this.rules.at(-1).rule_version) return recent;
    const params = new URLSearchParams({filters: JSON.stringify({rule_version: version}), page_size: 1});
    const page = await this.get("purchase_rule?" + params);
    if (page.total === 1 && page.items.length === 1 && page.items[0].data.rule_version === version) {
      return page.items[0].data;
    }
  }

  async downloadQuote() {
    const id = this.order?.data.quote;
    if (!id || !this.mine || !this.can("purchase_quote.read")) return;
    const q = await this.get("purchase_quote/items/" + encodeURIComponent(id));
    if (q.record_id !== id || q.data.supplier !== this.order.data.supplier) throw new APIError(400, {code: "purchase.invalid_quote"});
    const doc = q.data.document;
    const params = new URLSearchParams({object_key: "purchase_quote", field_key: "document", record_id: id});
    const blob = await request("uploads/" + encodeURIComponent(doc.file_id) + "?" + params, undefined, this.auth, undefined, true);
    if (doc.size !== blob.size || doc.content_sha256 !== await digest(blob)) throw new APIError(400, {code: "purchase.invalid_quote"});
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = "供应商报价单" + (doc.content_type === "application/pdf" ? ".pdf" : ".txt");
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  }

  async read(id) {
    if (this.can("purchase_rule.read")) {
      const rules = await this.get("purchase_rule?sort=-rule_version&page_size=10");
      this.rules = rules.items.map(r => r.data);
      this.rule = this.rules[0];
    }
    if (this.publishing) return;
    const params = new URLSearchParams({page: this.page, page_size: 12, sort: "-created_at"});
    if (this.filter) params.set("filters", JSON.stringify({status: this.filter}));
    this.list = await this.get("purchase?" + params);
    const target = id || this.list.items[0]?.record_id;
    this.order = null;
    if (!target) return;
    const path = "purchase/items/" + encodeURIComponent(target);
    const [order, lines, history] = await Promise.all([
      this.get(path),
      this.get(path + "/related/purchase_line?page_size=100"),
      this.can("purchase_decision.read") ? this.get(path + "/related/purchase_decision") : null,
    ]);
    this.order = order;
    this.lines = lines.items.map(r => ({...r.data, id: r.record_id}));
    this.completeLines = !lines.has_next && this.lines.length === order.data.line_count &&
      this.lines.every(row => row.id && row.purchase === target) &&
      new Set(this.lines.map(row => row.id)).size === this.lines.length;
    this.history = history?.items.map(r => ({
      ...r.data, actorName: r.create_by === r.data.actor ? r.create_by_name || r.data.actor : r.data.actor,
    })).sort((a, b) => a.revision - b.revision);
  }

  // Pin the input and the key together. Retrying a lost response must never
  // turn into a new operation on a different revision, rule or order.
  command(action, data, denial) {
    const record = ["amend_draft", "submit", "review", "approve"].includes(action) ? this.order : null;
    const before = record?.data;
    const expected = {
      submit: this.rule && statuses[route(before?.total_cents, this.rule.limit_cents)],
      approve: "已通过", review: "已通过", open_draft: "草稿", amend_draft: "草稿",
      publish_rule: "版本 " + (data.expected_version + 1),
    }[action];
    return {action, data, denial, expected, before, id: record?.record_id, key: crypto.randomUUID(),
      count: this.list?.total, decisions: this.history?.length, rule: this.rule};
  }

  async execute(cmd) {
    this.receipt = cmd;
    const {action, id, data, key} = cmd;
    const path = id ? "purchase/items/" + encodeURIComponent(id) : "purchase";
    let response, error;
    if (cmd.quote) {
      lockForRetry(true);
      $("#notice").textContent = "正在核对报价单和扫描结果…";
      try {
        data.quote_id = await cmd.quote.bind(this.auth, data.supplier);
        delete cmd.quote;
      } catch (e) {
        if (e.status === 401) throw e;
        if (!cmd.quote.upload || (e instanceof APIError && e.status < 500)) {
          this.receipt = null;
          lockForRetry(false);
          report(e instanceof APIError ? e.message : "未收到上传回执", "未发起建单，请检查文件后重新保存。", false);
        } else {
          report("报价单尚未确认", "请用原请求继续核对，尚未发起建单。", false, true);
        }
        return;
      }
    }
    try {
      response = await request("records/" + path + "/actions/purchase." + action, {data}, this.auth, key);
    } catch (e) {
      if (e.status === 401) throw e;
      if (!(e instanceof APIError) || e.status >= 500) {
        lockForRetry(true);
        report("结果未知，请用原请求重试", "请先核对原请求，避免重复写入。", false, true);
        return;
      }
      error = e;
    }
    const selected = id || response?.output?.id || this.order?.record_id;
    if (!error && action === "open_draft") {
      this.page = 1;
      this.filter = "";
    }
    if (!error && this.filter && id && response.output.status !== this.filter) {
      this.page = 1;
      this.filter = "";
    }
    let applied;
    try {
      await this.read(selected);
      if (!error && (action === "publish_rule" || action === "submit")) {
        applied = await this.ruleAt(response.output.rule_version);
      }
    } catch (e) {
      if (e.status === 401) throw e;
      $("#surface").replaceChildren();
      lockForRetry(true);
      report("已收到操作回执，但未能回读记录", "请用原请求重试核对。", false, true);
      return;
    }
    lockForRetry(false);
    this.render();
    const current = this.order?.data;
    const replay = response?.replayed;
    const proof = `<details><summary>查看请求编号</summary>${esc(action)} · ${esc(key)}
      ${error ? `<br>HTTP ${error.status} · ${esc(error.code)} · ${esc(error.requestID)}` : ""}
      ${response?.output?.id || id ? "<br>单据 " + esc(response?.output?.id || id) : ""}</details>`;
    if (cmd.denial) {
      const correct = error?.code === cmd.denial && error.status === (cmd.denial === "purchase.rule_conflict" ? 409 : 403);
      const unchanged = action === "publish_rule"
        ? this.rule?.rule_version === cmd.rule?.rule_version && this.rule?.limit_cents === cmd.rule?.limit_cents
        : id ? current.status === cmd.before.status && current.revision === cmd.before.revision &&
            this.history?.length === cmd.decisions
          : this.list.total === cmd.count;
      const actual = error ? esc(error.message) : "请求意外成功，请核对数据";
      const facts = action === "publish_rule" ? "版本和门槛" : id ? "状态、修订号和审批记录数" : "列表总数";
      report(correct && unchanged ? "已按预期拒绝" : "结果与预期不符",
        `预期拒绝 · ${esc(reasons[cmd.denial])}<br>实际 · ${actual}，${facts}${unchanged ? "未变" : "有变化"}${proof}`, correct && unchanged);
      return;
    }
    if (error) {
      const conflict = action === "amend_draft" && error.code === "purchase.revision_conflict";
      report(conflict ? "草稿已被修改" : error.message,
        (conflict ? "本次修改未保存。已显示最新明细，请核对后重新修改。" : "") + proof, false);
      return;
    }
    const out = response.output;
    let actual, match, explanation;
    if (action === "publish_rule") {
      actual = applied ? `版本 ${applied.rule_version}` : "未查到对应版本";
      match = applied && out.rule_version === data.expected_version + 1 &&
        applied.limit_cents === data.limit_cents && out.limit_cents === applied.limit_cents;
      if (match && this.rule.rule_version !== applied.rule_version) {
        explanation = `原请求发布了版本 ${applied.rule_version}（${money(applied.limit_cents)}）。当前使用版本 ${this.rule.rule_version}（${money(this.rule.limit_cents)}）。`;
      }
    } else if (cmd.draft) {
      actual = statuses[current.status];
      const editing = action === "amend_draft";
      match = out.id === this.order.record_id && out.revision === current.revision && actual === cmd.expected &&
        this.completeLines && current.revision === (editing ? data.revision + 1 : 1) &&
        (!editing || (out.id === id && current.applicant === cmd.before.applicant)) &&
        current.supplier === (editing ? cmd.before.supplier : data.supplier) &&
        (current.quote || "") === ((editing ? cmd.before.quote : data.quote_id) || "") &&
        current.total_cents === cmd.draft.total && cmd.draft.matches(out, this.lines);
    } else {
      actual = statuses[current.status];
      const trail = new ApprovalTrail(this.order, this.history);
      match = trail.matches(cmd, out, this.auth.user.user_id, action === "submit" ? applied : cmd.before);
      if (match && action === "submit") {
        const change = applied.rule_version === cmd.rule.rule_version ? "" :
          `预估时门槛为 ${money(cmd.rule.limit_cents)}，提交时已调整为 ${money(applied.limit_cents)}（版本 ${applied.rule_version}）。`;
        const progress = current.revision === out.revision ? "" : `目前${actual}。`;
        if (change || progress) explanation = `${change}本单提交后进入“${statuses[out.status]}”。${progress}`;
      }
    }
    if (cmd.firstResult) {
      match &&= replay && cmd.firstResult.id === out.id &&
        cmd.firstResult.revision === out.revision && cmd.firstResult.rule_version === out.rule_version &&
        cmd.firstResult.status === out.status && cmd.firstResult.limit_cents === out.limit_cents;
    } else {
      cmd.firstResult = out;
    }
    const title = match ? (replay ? "已重放原请求" : actions[action] + "成功") : "当前记录与预期不符";
    const summary = match && explanation ? explanation : !match && cmd.expected === actual ?
      "状态相同，但回执和记录未能核对一致，请刷新查看详情。" : `预期 · ${cmd.expected}　实际 · ${actual}`;
    report(title, esc(summary) + proof, match, true);
  }

  render() {
    const root = $("#surface");
    if (this.publishing) {
      root.innerHTML = rulesPanel(this);
    } else {
      root.innerHTML = `<div class="split">${directory(this)}<article id="detail">${orderPanel(this)}</article></div>`;
    }
  }
}

function rulesPanel(desk) {
  const rule = desk.rule;
  return `<div class="split rules">
    <form id="publish">
      <h2>当前门槛</h2>
      <strong class="amount">${rule ? money(rule.limit_cents) : "尚未发布"}</strong>
      <p>${rule ? "版本 " + rule.rule_version + " · " + when(rule.effective_at) : "请先发布首版门槛，采购员才能提交。"}</p>
      <label>新门槛（元）<input name="limit" required inputmode="decimal" value="${rule?.limit_cents === 500000 ? "8000.00" : "5000.00"}"></label>
      <button class="primary" type="submit">发布门槛</button>
      ${rule ? '<button type="button" class="negative" data-act="stale">验证旧版发布被拒</button>' : ""}
    </form>
    <article><h2>近 10 版发布记录</h2>
      <p>已提交的单据保留当时的门槛，草稿以提交时的规则为准。</p>
      ${desk.rules.map(r => `<div class="entry"><b>版本 ${r.rule_version}</b><span>${money(r.limit_cents)}</span><small>${when(r.effective_at)}</small></div>`).join("")}
    </article>
  </div>`;
}

function directory(desk) {
  const {list, page, order, filter} = desk;
  return `<aside>
    <div class="listHead"><b>共 ${list.total} 单</b>
      <select aria-label="按状态筛选" id="filter"><option value="">全部状态</option>
        ${Object.entries(statuses).map(([key, label]) =>
          `<option value="${key}" ${filter === key ? "selected" : ""}>${label}</option>`).join("")}
      </select></div>
    <div class="items">${list.items.map(r => `<button class="item" data-act="select" data-id="${esc(r.record_id)}"
      aria-current="${r.record_id === order?.record_id}">
      <span><b>${esc(r.data.supplier)}</b>${tag(r.data.status)}</span>
      <span><small>${esc(short(r.record_id))}</small>${money(r.data.total_cents)}</span>
    </button>`).join("")}</div>
    ${page > 1 || list.has_next ? `<div class="pager"><button data-act="prev" ${page === 1 ? "disabled" : ""}>上一页</button>
      第 ${page} 页<button data-act="next" ${!list.has_next ? "disabled" : ""}>下一页</button></div>` : ""}
  </aside>`;
}

function decision(desk) {
  const {data: order} = desk.order;
  const submit = desk.can("purchase.submit") && desk.mine;
  if (order.status === "draft" && submit) {
    if (!desk.rule) return "<p>尚无门槛，请先切换到规则管理员发布。</p>";
    return `<p>按当前版本 ${desk.rule.rule_version} 的 ${money(desk.rule.limit_cents)} 门槛，预计提交后为
      ${statuses[route(order.total_cents, desk.rule.limit_cents)]}。</p><button class="primary" data-act="submit">提交审批</button>`;
  }
  if (order.status === "pending_review" || order.status === "pending_manager") {
    const action = order.status === "pending_review" ? "review" : "approve";
    if (desk.can("purchase." + action)) {
      if (desk.mine) return `<button class="negative" data-act="self">验证本人审批被拒</button>`;
      return `<button class="primary" data-act="${action}">${actions[action]}</button>`;
    }
    if (desk.can("purchase.review") || desk.can("purchase.approve")) {
      return '<button class="negative" data-act="wrong">验证跨岗位审批被拒</button>';
    }
    if (!desk.viewer) return '<button class="negative" data-act="unauthorized">验证越权审批被拒</button>';
  }
  return "";
}

function orderPanel(desk) {
  const {order, lines, history, viewer} = desk;
  if (!order) return `<h2>暂无匹配的采购单</h2><p>请切换筛选条件或使用采购员账号建单。</p>`;
  const o = order.data;
  const hidden = ["limit_cents", "rule_version", "quote"].every(k =>
    !Object.hasOwn(o, k) && desk.list.items.every(r => !Object.hasOwn(r.data, k)));
  const facts = viewer
    ? `<p class="${hidden ? "safe" : "warning"}">${!hidden ? "异常 · 返回了受限字段" :
      o.status === "draft" ? "草稿尚未绑定规则，请选已提交的单据检查字段权限。" :
      "当前列表与详情均未返回门槛和规则版本。申请人与创建人可见。"}</p>`
    : o.rule_version ? `<p>提交时门槛 <b>${money(o.limit_cents)}</b> · 版本 ${o.rule_version}
      ${desk.rule && desk.rule.rule_version !== o.rule_version ? "　当前已为版本 " + desk.rule.rule_version : ""}</p>` : "";
  return `<div class="row"><div><small>${esc(short(order.record_id))} · 第 ${o.revision} 次修订</small>
      <h2 class="supplier">${esc(o.supplier)}</h2></div>${tag(o.status)}</div>
    <div class="row summary"><strong class="amount">${money(o.total_cents)}</strong>
      <small>申请人　${esc(o.applicant === order.create_by ? order.create_by_name || o.applicant : o.applicant)}</small></div>
    ${facts}
    <div class="decision">${decision(desk)}</div>
    ${o.status === "draft" && desk.can("purchase.amend_draft")
      ? desk.completeLines ? '<button data-act="edit">修改明细</button>' : '<p class="warning">明细不完整，请刷新后再修改。</p>' : ""}
    ${o.quote && desk.mine && desk.can("purchase_quote.read") ? '<button data-act="quote">下载供应商报价单</button>' : ""}
    <h3>采购明细 · ${lines.length} 行</h3>
    <table><thead><tr><th>物料</th><th>数量</th><th>单价</th><th>小计</th></tr></thead>
    <tbody>${lines.map(l => `<tr><td>${esc(l.sku)}</td><td>${l.quantity}</td><td>${money(l.unit_cents)}</td><td>${money(l.unit_cents * l.quantity)}</td></tr>`).join("")}</tbody></table>
    ${history ? `<h3>审批记录 · ${history.length} 次</h3>${history.map(d =>
      `<div class="entry"><b>${esc(statuses[d.before_status])} → ${esc(statuses[d.after_status])}</b>
       <span>${esc(d.actorName)}</span><small>${when(d.decided_at)}</small></div>`).join("") || "<p>提交后会在这里显示审批进度。</p>"}` : "<p>当前账号无权查看审批记录。</p>"}`;
}

function lineInputs(line, index) {
  return `<div class="line" data-line="${esc(line.id)}">
    <label><span>物料 ${index + 1}</span><input name="sku${index}" value="${esc(line.sku)}" required maxlength="64"></label>
    <label>数量<input name="qty${index}" value="${esc(line.quantity)}" required inputmode="numeric" pattern="[1-9][0-9]*"></label>
    <label>单价（元）<input name="unit${index}" value="${line.unit_cents ? decimal(line.unit_cents) : ""}" inputmode="decimal" required></label>
    <button type="button" data-act="removeLine">移除</button>
  </div>`;
}

function compose(editing = false) {
  const order = editing ? desk.order : null;
  const lines = editing ? desk.lines : [
    {sku: "USB", quantity: 2, unit_cents: 150}, {sku: "SSD", quantity: 1, unit_cents: 499700},
  ];
  const heading = order ? `<small>${esc(short(order.record_id))} · 第 ${order.data.revision} 次修订</small>
    <h2 class="supplier">修改明细 · ${esc(order.data.supplier)}</h2>
    <p>供应商和原有报价单保持不变。${desk.mine ? "保存后请核对金额，再提交审批。" : "只有原申请人可以提交审批。"}</p>`
    : `<h2>新建采购单</h2>
    <p>用两行明细测试审批金额边界，可修改数量和单价。</p>
    <div class="actions">${[500000, 500001, 600000].map(n =>
      `<button type="button" data-act="preset" data-total="${n}">${money(n)}</button>`).join("")}</div>
    <label>供应商<input name="supplier" required maxlength="120" value="星河办公用品"></label>
    ${desk.can("purchase_quote.create") ? '<label>供应商报价单（选填，仅本人可下载）<input type="file" name="quote" accept=".pdf,.txt,application/pdf,text/plain"><small>PDF 或纯文本，最大 1 MiB。保存后不可替换。</small></label>' : ""}`;
  $("#detail").innerHTML = `<form id="draft" data-mode="${editing ? "edit" : "new"}">
    ${heading}
    <div id="draftLines">${lines.map(lineInputs).join("")}</div>
    <div class="actions"><button type="button" data-act="addLine">增加一行</button><small id="lineCount"></small></div>
    <div class="row total"><b>合计</b><output id="amount"></output></div>
    <div class="actions"><button class="primary" type="submit">${editing ? "保存修改" : "保存草稿"}</button><button type="button" data-act="cancel">取消</button></div>
  </form>`;
  updateLines();
  $("#draft input").focus();
}

function updateLines() {
  const rows = document.querySelectorAll("#draftLines .line");
  rows.forEach((row, i) => {
    row.querySelector("span").textContent = "物料 " + (i + 1);
    for (const field of row.querySelectorAll("input")) field.name = field.name.replace(/\d+$/, i);
    const button = row.querySelector("button");
    button.disabled = rows.length === 1;
    button.setAttribute("aria-label", "移除第 " + (i + 1) + " 行");
  });
  $("#lineCount").textContent = `共 ${rows.length} 行，最多 100 行`;
  $('[data-act="addLine"]').disabled = rows.length >= 100;
  draftInput();
}

function draftInput() {
  const rows = Array.from(document.querySelectorAll("#draftLines .line"), row => {
    const [sku, qty, unit] = row.querySelectorAll("input");
    return {id: row.dataset.line, item: {sku: sku.value.trim(), quantity: Number(qty.value), unit_cents: cents(unit.value)}};
  });
  const draft = new DraftLines(rows);
  const valid = rows.length > 0 && rows.length <= 100 && Number.isSafeInteger(draft.total) &&
    rows.every(({item}) => item.sku && Number.isSafeInteger(item.quantity) && item.quantity > 0);
  const duplicate = new Set(rows.map(r => r.item.sku)).size !== rows.length;
  $("#amount").textContent = !valid ? "请检查输入，金额最多两位小数" :
    duplicate ? "物料编码不能重复" : money(draft.total);
  return valid && !duplicate ? draft : null;
}

let desk;
let busy = false;
function report(title, message, ok, retry = false) {
  $("#notice").innerHTML = `<div class="feedback ${ok ? "good" : "bad"}">
    <div><b>${esc(title)}</b><div>${message}</div></div>
    ${retry ? '<button data-act="retry">原请求重试</button>' : ""}</div>`;
  $("#notice").scrollIntoView({block: "nearest"});
}

// While a write may have committed, only its original receipt may be
// retried. In particular, saving the still visible draft must not mint a key.
function lockForRetry(locked) {
  for (const element of document.querySelectorAll(".toolbar, #guide, #surface")) element.inert = locked;
}

function reset(message = "") {
  desk = null;
  lockForRetry(false);
  $("#work").hidden = true;
  $("#guide").open = false;
  for (const id of ["identity", "surface", "hint", "title", "steps", "notice"]) $("#" + id).replaceChildren();
  $("#login").reset();
  $("#auth").hidden = false;
  $("#loginError").textContent = message;
}

async function enter() {
  const fields = new FormData($("#login"));
  const auth = await request("auth/login", {login: fields.get("login").trim(), password: fields.get("password")});
  $("#login").reset();
  $("#loginError").textContent = "";
  if (auth.must_change_password || !auth.access_token) return reset("当前账号需要初始化，请确认本地开发配置。");
  const stock = tradeEnabled && StockDesk.accounts.some(([key]) => key === auth.default_role);
  desk = stock ? new StockDesk(auth) : new Desk(auth);
  $("#auth").hidden = true;
  $("#work").hidden = false;
  $("#identity").innerHTML = `<span>${esc(auth.user.name)} · ${esc(auth.roles[0].label)}</span><button data-act="logout">退出并换人</button>`;
  if (stock) {
    $('[data-act="new"]').hidden = true;
    desk.intro();
    await reload();
    $("#title").focus();
    return;
  }
  $("#title").textContent = desk.publishing ? "审批门槛" : "采购单";
  $("#hint").textContent = {
    buyer: "提交自己的草稿后，切换到对应岗位审批。",
    reviewer: "仅可复核提交时未超过门槛的采购单。",
    manager: "仅可审批提交时超过门槛的采购单。",
    buyer_manager: "可申请也可审批，但同一人不能审批自己的采购单。",
    rule_admin: "仅可管理规则，无权查看采购单。",
    viewer: "可查阅单据与明细，无权建单、审批或查看规则。",
  }[auth.default_role] || "";
  $('[data-act="new"]').hidden = !desk.can("purchase.open_draft");
  $("#steps").innerHTML = `<ol>
    <li>规则管理员发布 5,000 元。采购员保存 5,000 元草稿并用原请求重试，应仍为同一单和两条明细。</li>
    <li>提交后由复核员通过。5,000.01 元交采购经理。${standalone ? "用兼任经理提交超额单，应被禁止本人审批。" : "换复核员尝试审批经理的待办，应被拒绝。"}</li>
    <li>保留一张 6,000 元待经理审批单。把门槛改成 8,000 元，旧单仍等经理审批，新提交的 6,000 元走复核。</li>
    <li>换查阅人看已提交的单据，核对隐藏字段。验证按钮会发出真实请求，如权限配置有误可能写入演示库。</li>
  </ol>${desk.viewer ? '<button class="negative" data-act="readonly">验证只读账号建单被拒</button>' : ""}`;
  if (desk.can("purchase.submit") && !desk.publishing) {
    $("#steps").insertAdjacentHTML("beforeend", '<button class="negative" data-act="forbiddenRule">验证越权发布被拒</button>');
  }
  await reload();
  $("#title").focus();
}

async function reload(id) {
  $("#notice").replaceChildren();
  $("#surface").replaceChildren();
  await desk.read(id);
  desk.render();
}

async function guarded(task) {
  if (busy) return;
  busy = true;
  document.body.setAttribute("aria-busy", "true");
  try {
    await task();
  } catch (error) {
    if (!desk) {
      $("#loginError").textContent = [401, 403].includes(error.status) ? "邮箱或密码不正确，请重试。" : "登录失败，请检查账号或本地服务。";
    } else if (error.status === 401) {
      reset("登录已失效，请重新登录。");
    } else {
      report(error instanceof APIError ? error.message : "未能完成操作", "请刷新后重试。", false);
    }
  } finally {
    busy = false;
    document.body.removeAttribute("aria-busy");
  }
}

async function operate(button) {
  const {act, id, total} = button.dataset;
  if (tradeEnabled && desk instanceof StockDesk && act !== "logout") return desk.operate(button);
  const selected = desk.order;
  const command = (action, data, denial) => desk.execute(desk.command(action, data, denial));
  const revision = {revision: selected?.data.revision};
  switch (act) {
    case "logout": {
      try {
        await request("auth/logout", {}, desk.auth);
        reset();
      } catch {
        reset("已清除页面数据，服务器退出状态未确认。");
      }
      return;
    }
    case "refresh": return reload(selected?.record_id);
    case "select": return reload(id);
    case "prev": desk.page--; return reload();
    case "next": desk.page++; return reload();
    case "cancel": return desk.render();
    case "new":
      $("#notice").replaceChildren();
      return compose();
    case "edit":
      $("#notice").replaceChildren();
      return compose(true);
    case "addLine": case "removeLine": {
      const lines = $("#draftLines");
      if (act === "addLine") {
        if (lines.childElementCount >= 100) return;
        lines.insertAdjacentHTML("beforeend", lineInputs({quantity: 1}, lines.childElementCount));
        lines.lastElementChild.querySelector("input").focus();
      } else {
        if (lines.childElementCount <= 1) return;
        button.closest(".line").remove();
      }
      for (const preset of document.querySelectorAll("#draft [data-total]")) preset.disabled = true;
      return updateLines();
    }
    case "preset":
      for (const field of document.querySelectorAll("#draft .line input")) field.value = field.defaultValue;
      $('[name="unit1"]').value = decimal(Number(total) - 300);
      draftInput();
      return;
    case "retry": return desk.execute(desk.receipt);
    case "quote": return desk.downloadQuote();
    case "submit": case "review": case "approve": return command(act, revision);
    case "self": return command("approve", revision, "purchase.self_approval");
    case "wrong": return command(desk.can("purchase.review") ? "review" : "approve", revision, "purchase.wrong_approver");
    case "unauthorized": return command(selected.data.status === "pending_manager" ? "approve" : "review", revision, "auth.permission_denied");
    case "readonly":
      return command("open_draft", {supplier: "只读权限检查", lines: [{sku: "USB", quantity: 1, unit_cents: 100}]}, "auth.permission_denied");
    case "forbiddenRule":
      return command("publish_rule", {expected_version: desk.rule?.rule_version || 0,
        limit_cents: desk.rule?.limit_cents === 500000 ? 800000 : 500000}, "auth.permission_denied");
    case "stale":
      return command("publish_rule", {expected_version: desk.rule.rule_version - 1,
        limit_cents: desk.rule.limit_cents === 500000 ? 800000 : 500000}, "purchase.rule_conflict");
  }
}

// A preview host supplies its own project identities. Never preselect a
// sample account there, even if the preview URL has a local role shortcut.
const standalone = window === window.top;
if (standalone) {
  $('[name="login"]').defaultValue = accounts[0][0] + "@example.com";
  $("#actors").innerHTML = accounts.map(([key, role, purpose], i) =>
    `<label><input type="radio" name="account" value="${key}" ${i === 0 ? "checked" : ""}><span>${role}<small>${purpose}</small></span></label>`).join("");
} else {
  $("#login h2").textContent = "验收岗位登录";
  const hint = document.createElement("p");
  hint.textContent = "请在预览中选择岗位，核对邮箱后登录。也可以直接输入项目账号。";
  $("#actors").replaceWith(hint);
}
document.addEventListener("change", event => {
  if (event.target.name === "account") {
    $('[name="login"]').value = event.target.value + "@example.com";
    $('[name="password"]').value = "";
    $("#loginError").textContent = "";
  }
  if (event.target.id === "filter" && !busy) {
    desk.filter = event.target.value;
    desk.page = 1;
    guarded(() => reload());
  }
});
document.addEventListener("input", event => {
  if (event.target.closest("#draft")) draftInput();
  if (event.target.name === "login") {
    if (event.isTrusted) $('[name="password"]').value = "";
    for (const radio of document.querySelectorAll("[name=account]")) radio.checked = radio.value + "@example.com" === event.target.value;
  }
});
document.addEventListener("click", event => {
  const button = event.target.closest("button[data-act]");
  if (button) guarded(() => operate(button));
});
document.addEventListener("submit", event => {
  event.preventDefault();
  guarded(async () => {
    switch (event.target.id) {
      case "login": return enter();
      case "stock-form": return desk.submit(event.submitter, new FormData(event.target));
      case "draft": {
        const draft = draftInput();
        if (!draft) return;
        if (event.target.dataset.mode === "edit") {
          const changes = draft.changes(desk.lines);
          if (!changes.add.length && !changes.replace.length && !changes.remove.length) {
            return report("明细没有变化", "请修改明细后再保存，或取消返回原单。", false);
          }
          const edit = desk.command("amend_draft", {revision: desk.order.data.revision, changes});
          edit.draft = draft;
          return desk.execute(edit);
        }
        const supplier = event.target.elements.supplier.value.trim();
        if (!supplier) return report("请填写供应商", "供应商名称不能为空。", false);
        const cmd = desk.command("open_draft", {supplier, lines: draft.rows.map(r => r.item)});
        cmd.draft = draft;
        const file = event.target.elements.quote?.files[0];
        if (file) {
          if (!file.size || file.size > 1048576) return report("请检查报价单大小", "请选择非空且不超过 1 MiB 的文件。", false);
          cmd.quote = new SupplierQuote(file);
        }
        return desk.execute(cmd);
      }
      case "publish": {
        const limit = cents($('[name="limit"]').value);
        if (!limit) return report("门槛无效", "请输入大于零且最多两位小数的金额。", false);
        return desk.execute(desk.command("publish_rule", {expected_version: desk.rule?.rule_version || 0, limit_cents: limit}));
      }
    }
  });
});

// A shortcut selects a local login only. Identity still decides which
// permissions belong to the authenticated user.
const shortcut = new URLSearchParams(location.hash.slice(1)).get("role");
const localAccounts = new Map(accounts.map(([key, , , role]) => [role || key, key]));
if (standalone && localAccounts.has(shortcut)) {
  $('[name=account][value="' + localAccounts.get(shortcut) + '"]').click();
}
