"""Run the procurement → receipt → sale → partial return flow with real local accounts."""
import os
from playwright.sync_api import expect, sync_playwright
from check_review import ARTIFACTS, BATCH, Review, host
from trade_evidence import artifacts, record

SKU = "USB-" + BATCH
SALE = "SO-" + BATCH
LIMITED = "SSD-" + BATCH


class Trade(Review):
    def stock(self, selector, action, status=200, code=None):
        with self.page.expect_response("**/actions/stock." + action) as result:
            self.click(selector)
        response = result.value
        assert response.status == status, (action, response.status, self.notice.inner_text())
        if code:
            assert response.json()["code"] == code, (action, self.notice.inner_text())
        else:
            expect(self.notice.locator(".good")).to_be_visible()
        return response

    def quantities(self, available, held, consumed):
        expect(self.detail.locator(".stock-numbers b")).to_have_text([str(n) for n in (available, held, consumed)])

    def choose(self, card, sku=SKU):
        self.click(f'[data-id="{card}"]')
        expect(self.detail.locator("h2")).to_have_text(sku)

    def receipt(self, order, line):
        self.login("keeper")
        self.click(f'[data-id="{order}"]')
        selector = f'button[data-line="{line}"]'
        card = self.stock(selector, "register").json()["output"]["id"]
        expect(self.detail).to_contain_text("当前可用 0 件")
        lost = {}

        def withhold(route):
            response = route.fetch()
            lost.update(status=response.status, entry=response.json()["output"]["entry"],
                        key=route.request.headers["idempotency-key"], data=route.request.post_data)
            route.abort("failed")

        self.page.route("**/actions/stock.receive", withhold, times=1)
        self.click(selector)
        assert lost["status"] == 200
        expect(self.page.locator("#surface")).to_have_attribute("inert", "")
        replay = self.stock('[data-act="retry"]', "receive")
        assert replay.json()["message"] == "backend.action.idempotent_replay"
        assert replay.request.headers["idempotency-key"] == lost["key"] and replay.request.post_data == lost["data"]
        again = self.stock(selector, "receive")
        assert again.request.headers["idempotency-key"] != lost["key"]
        same_entry = again.json()["output"]["entry"] == replay.json()["output"]["entry"] == lost["entry"]
        assert same_entry and lost["entry"]
        expect(self.notice).to_contain_text("未重复入库")
        expect(self.detail).to_contain_text("当前可用 10 件 · 累计收货 10 件")
        self.picture("trade-received")
        return card, {"quantity": again.json()["output"]["quantity"],
                      "replay": replay.json()["message"], "same_entry": same_entry}

    def sell(self, card):
        self.login("clerk")
        self.choose(card)
        denied = self.stock('[data-act="deny-audit"]', "reconcile", 403, "auth.permission_denied")
        expect(self.notice).to_contain_text("已按预期拒绝")
        self.quantities(10, 0, 0)
        self.page.fill("[name=sale]", SALE)
        self.page.fill("[name=qty]", "6")
        self.stock('[value="reserve"]', "reserve")
        self.quantities(4, 6, 0)
        self.stock('[value="confirm"]', "confirm")
        self.quantities(4, 0, 6)
        expect(self.detail.locator("[name=qty]")).to_have_value("6")
        self.picture("trade-sale-mobile", 390)
        self.act("new-sale")
        self.page.fill("[name=qty]", "5")
        self.stock('[value="reserve"]', "reserve", 409, "stock.insufficient")
        self.quantities(4, 0, 6)
        return {"status": denied.status, "code": denied.json()["code"]}

    def take_back(self, card):
        self.login("keeper")
        self.act("outbound")
        with self.page.expect_response("**/api/records/stock_hold?*") as result:
            self.choose(card)
        holds = result.value.json()["items"]
        assert len(holds) == 1 and {"reserved_by", "hold_entry"}.isdisjoint(holds[0]["data"])
        expect(self.detail.locator("[name=sale]")).to_have_value(SALE)
        self.page.fill("[name=qty]", "2")
        first = self.stock('[value="return"]', "return")
        self.quantities(6, 0, 4)
        expect(self.detail).to_contain_text("出库 6 件 · 已退 2 件 · 可退 4 件")
        replay = self.stock('[data-act="retry"]', "return")
        assert first.json()["output"] == replay.json()["output"]
        self.page.fill("[name=qty]", "5")
        denied = self.stock('[value="return"]', "return", 409, "stock.return_exceeds_shipment")
        expect(self.notice).to_contain_text("退货超过原单可退数量")
        expect(self.detail.locator("[name=qty]")).to_have_value("5")
        self.quantities(6, 0, 4)
        self.picture("trade-return")
        return {"status": denied.status, "code": denied.json()["code"]}

    def audit(self, card):
        self.login("auditor")
        self.choose(card)
        result = self.stock('[data-act="reconcile"]', "reconcile").json()["output"]
        expected = dict(received=10, returned=2, available=6, held=0, consumed=4, movements=4,
                        reservations=1, received_value="12.50", held_value="0.00", consumed_value="5.00")
        assert result == expected, result
        self.quantities(6, 0, 4)
        expect(self.detail).to_contain_text("净出库成本")
        expect(self.detail).to_contain_text("¥5.00")
        expect(self.detail.locator("details")).to_have_count(4)
        self.detail.locator("details summary").first.click()
        expect(self.detail.locator("details").first).to_contain_text("分录")
        self.picture("trade-audit")
        self.picture("trade-audit-mobile", 390)
        return result


def concurrent_sale(browser, first, card):
    # Two independent sessions of the same salesperson use separate sale
    # numbers. Hold both requests at the browser boundary before forwarding.
    second = Trade(browser)
    sessions = [first, second]
    waiting = []

    def ready(route):
        waiting.append(route)
        if len(waiting) == 2:
            for req in waiting:
                req.continue_()

    for index, ui in enumerate(sessions):
        ui.login("clerk")
        ui.choose(card, LIMITED)
        ui.quantities(1, 0, 0)
        ui.page.fill("[name=sale]", f"LAST-{BATCH}-{index}")
        ui.page.route("**/actions/stock.reserve", ready, times=1)
    with first.page.expect_response("**/actions/stock.reserve") as a, second.page.expect_response("**/actions/stock.reserve") as b:
        for ui in sessions:
            ui.page.locator('[value="reserve"]').click()
    results = [a.value, b.value]
    statuses = sorted(r.status for r in results)
    assert len(waiting) == 2 and statuses == [200, 409]
    assert len({r.request.headers["idempotency-key"] for r in results}) == 2
    for ui, response in zip(sessions, results):
        ui.idle()
        if response.status == 409:
            # The losing response can belong to the page we close below.
            refusal = response.json()["code"]
            assert refusal == "stock.insufficient"
            expect(ui.notice).to_contain_text("可用库存不足")
        else:
            winner = ui
            ui.quantities(0, 1, 0)
    winner.stock('[value="confirm"]', "confirm")
    winner.quantities(0, 0, 1)
    second.close()
    first.login("auditor")
    first.choose(card, LIMITED)
    result = first.stock('[data-act="reconcile"]', "reconcile").json()["output"]
    assert result == dict(received=1, returned=0, available=0, held=0, consumed=1, movements=3,
                          reservations=1, received_value="5000.00", held_value="0.00", consumed_value="5000.00")
    print("PASS  two browser sessions, one shipment, one insufficient-stock refusal", flush=True)
    return {"sessions": len(sessions), "responses": statuses, "refusal": refusal, "stock": result}


def initial(browser, report):
    report["phase"] = "purchase"
    ui = Trade(browser)
    ui.picture("trade-login")
    ui.publish(500000)
    ui.login("buyer")
    ui.act("new")
    ui.page.fill("[name=supplier]", "进销存验收 " + BATCH)
    for field, value in dict(sku0=SKU, qty0="10", unit0="1.25", sku1=LIMITED, unit1="5000").items():
        ui.page.fill(f"[name={field}]", value)
    draft = ui.perform("#draft button[type=submit]", "open_draft").json()["output"]
    assert draft["total_cents"] == 501250
    order, line = draft["id"], draft["added_ids"][0]
    ui.perform('[data-act="submit"]', "submit")
    ui.login("keeper")
    ui.page.select_option("#filter", "pending_manager")
    ui.idle()
    ui.click(f'[data-id="{order}"]')
    denied = ui.stock(f'button[data-line="{line}"]', "register", 409, "stock.purchase_not_approved")
    report["unapproved"] = {"status": denied.status, "code": denied.json()["code"]}
    expect(ui.notice).to_contain_text("已按预期拒绝")
    ui.login("manager")
    ui.select(order)
    ui.approve("approve")
    report["phase"] = "receive_replay"
    card, report["receipt"] = ui.receipt(order, line)
    other = f'button[data-line="{draft["added_ids"][1]}"]'
    last = ui.stock(other, "register").json()["output"]["id"]
    ui.stock(other, "receive")
    report["phase"] = "concurrent_sale"
    report["concurrent_sale"] = concurrent_sale(browser, ui, last)
    report["phase"] = "sale"
    report["unauthorized_audit"] = ui.sell(card)
    report["phase"] = "return"
    report["excess_return"] = ui.take_back(card)
    report["phase"] = "reconcile"
    report["before_restart"] = ui.audit(card)
    ui.close()
    print("PASS  authenticated purchase, forbidden receipt, replay, sale, return and audit", report["before_restart"], flush=True)
    return card


if __name__ == "__main__":
    os.umask(0o077)
    with sync_playwright() as playwright:
        chrome = playwright.chromium.launch(channel="chrome", headless=True)
        with record(ARTIFACTS, BATCH, chrome.version) as report:
            report["phase"] = "start"
            with host("trade"):
                report["initial_build"] = artifacts(ARTIFACTS)
                card = initial(chrome, report)
            report["phase"] = "restart"
            with host("trade"):
                report["restart_build"] = artifacts(ARTIFACTS)
                ui = Trade(chrome)
                report["after_restart"] = ui.audit(card)
                ui.close()
        print("PASS  original stock and ledger report after host restart", flush=True)
        chrome.close()
