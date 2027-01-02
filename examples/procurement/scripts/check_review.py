"""Exercise the local procurement UI and restart its single SQLite host."""
import argparse
from contextlib import contextmanager
import os
from pathlib import Path
import secrets
import socket
import subprocess
import time
from urllib.error import URLError
from urllib.request import urlopen

from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[1]
ARTIFACTS = ROOT.parents[1] / ".artifacts/procurement-review"
BASE = "http://127.0.0.1:8196"
BATCH = secrets.token_hex(3).upper()
QUOTE = f"青禾文具 {BATCH}\n报价合计 5000 元\n".encode()


@contextmanager
def host(*args):
    with socket.socket() as sock:
        if sock.connect_ex(("127.0.0.1", 8196)) == 0:
            raise RuntimeError("Port 8196 is occupied. The browser check needs to own the restart.")
    process = subprocess.Popen([ROOT / "scripts/review.sh", *args], cwd=ROOT)
    try:
        for _ in range(600):
            if process.poll() is not None:
                raise RuntimeError("Review host exited. Stop the existing instance before testing.")
            try:
                with urlopen(BASE + "/index.html", timeout=1) as result:
                    if "采购验收" in result.read().decode() and process.poll() is None:
                        break
            except (URLError, TimeoutError):
                pass
            time.sleep(0.2)
        else:
            raise RuntimeError("Review host failed to start")
        yield
    finally:
        if process.poll() is None:
            process.terminate()
        process.wait(timeout=25)


class Review:
    def __init__(self, browser):
        self.page = browser.new_page(viewport={"width": 1280, "height": 900})
        self.page.set_default_timeout(6000)
        self.errors = []
        self.page.on("pageerror", lambda err: self.errors.append(str(err)))
        self.page.goto(BASE)
        self.notice = self.page.locator("#notice")
        self.detail = self.page.locator("#detail")

    def idle(self):
        self.page.wait_for_selector("body:not([aria-busy])")
        assert not self.errors, self.errors

    def click(self, selector):
        self.page.locator(selector).click()
        self.idle()

    def act(self, action):
        self.click(f'[data-act="{action}"]')

    def picture(self, name, width=1280):
        self.page.set_viewport_size({"width": width, "height": 900})
        assert self.page.evaluate("document.documentElement.scrollWidth <= innerWidth")
        self.page.screenshot(path=ARTIFACTS / f"{name}.png", full_page=True)
        self.page.set_viewport_size({"width": 1280, "height": 900})

    def logout(self):
        self.act("logout")
        expect(self.page.locator("#surface")).to_be_empty()
        expect(self.notice).to_be_empty()
        expect(self.page.locator("[name=password]")).to_have_value("")
        assert not any(c["name"] == "domainry_identity_refresh" for c in self.page.context.cookies())
        assert self.page.evaluate("!localStorage.length && !sessionStorage.length")

    def login(self, who):
        if self.page.locator("#work").is_visible():
            self.logout()
        self.page.locator(f'[name=account][value="{who}"]').check()
        expect(self.page.locator("[name=login]")).to_have_value(who + "@example.com")
        self.page.fill("[name=password]", "Domainry!123")
        with self.page.expect_response(BASE + "/api/auth/login") as result:
            self.page.press("[name=password]", "Enter")
        assert result.value.ok and result.value.json()["must_change_password"] is False
        self.idle()
        expect(self.page.locator("#work")).to_be_visible()
        expect(self.page.locator(".split")).to_be_visible()

    def perform(self, button, action, expected=200, code=None):
        with self.page.expect_response("**/actions/purchase." + action) as result:
            self.click(button)
        response = result.value
        assert response.status == expected, (action, response.status, self.notice.text_content())
        if code:
            assert response.json()["code"] == code
            expect(self.notice).to_contain_text("已按预期拒绝")
        else:
            expect(self.notice.locator(".good")).to_be_visible()
        return response

    def denied(self, button, action, code="auth.permission_denied", status=403):
        self.perform(f'[data-act="{button}"]', action, status, code)

    def publish(self, cents):
        self.login("rules")
        expect(self.page.locator("#detail")).to_have_count(0)
        current = self.page.locator("#publish .amount").inner_text()
        if current == f"¥{cents // 100:,}.00":
            return
        self.page.fill("[name=limit]", str(cents // 100))
        result = self.perform("#publish [type=submit]", "publish_rule")
        assert result.json()["output"]["limit_cents"] == cents

    def drop_draft_receipt(self):
        # Withhold one reply at each write boundary. Verify the original
        # quote and draft are replayed without another upload.
        captured = {}
        uploads = []

        def observe(request):
            if request.method == "POST" and request.url.startswith(BASE + "/api/uploads?"):
                uploads.append(request.url)

        def drop(route):
            response = route.fetch()
            captured[route.request.url] = (response.status, response.json(),
                                           route.request.headers["idempotency-key"], route.request.post_data)
            route.abort("failed")

        quote = BASE + "/api/records/purchase_quote"
        self.page.on("request", observe)
        self.page.route(quote, drop, times=1)
        self.page.route("**/actions/purchase.open_draft", drop, times=1)
        self.click("#draft button[type=submit]")
        expect(self.notice).to_contain_text("报价单尚未确认")
        with self.page.expect_response(quote) as confirmed:
            self.act("retry")
        retry = confirmed.value
        status, body, key, data = captured[quote]
        assert retry.status == status == 201 and retry.headers["idempotency-replayed"] == "true"
        assert retry.request.headers["idempotency-key"] == key and retry.request.post_data == data
        assert retry.json()["record_id"] == body["record_id"]
        expect(self.notice).to_contain_text("结果未知")
        expect(self.page.locator("#surface")).to_have_attribute("inert", "")
        result = self.perform('[data-act="retry"]', "open_draft")
        self.page.remove_listener("request", observe)
        assert len(uploads) == 1 and result.request.post_data_json["data"]["quote_id"] == body["record_id"]
        status, body, key, data = captured[result.url]
        assert status == 200 and result.request.headers["idempotency-key"] == key
        assert result.request.post_data == data
        assert result.json()["message"] == "backend.action.idempotent_replay"
        assert result.headers["idempotency-replayed"] == "true"
        expect(self.notice).to_contain_text("已重放原请求")
        assert result.json()["output"] == body["output"]
        return result

    def download_quote(self):
        with self.page.expect_download() as result:
            self.act("quote")
        assert result.value.path().read_bytes() == QUOTE
        result.value.delete()

    def submit(self, supplier, total, status, replay=False, limit=500000):
        self.act("new")
        self.act_preset(total)
        self.page.fill("[name=supplier]", supplier + " " + BATCH)
        if replay:
            self.page.fill("[name=unit1]", "0.001")
            self.click("#draft button[type=submit]")
            expect(self.page.locator("#amount")).to_contain_text("两位小数")
            self.act_preset(total)
            self.page.locator('[name="quote"]').set_input_files({
                "name": "quote.txt", "mimeType": "text/plain", "buffer": QUOTE,
            })
            self.picture("draft-mobile", 390)
        before = int(self.page.locator(".listHead b").inner_text().split()[1])
        result = self.drop_draft_receipt() if replay else self.perform("#draft button[type=submit]", "open_draft")
        receipt = result.json()["output"]
        assert receipt["total_cents"] == total and len(receipt["added_ids"]) == 2
        if replay:
            retry = self.perform('[data-act="retry"]', "open_draft")
            assert retry.json()["output"] == receipt
            assert retry.json()["message"] == "backend.action.idempotent_replay"
            assert retry.headers["idempotency-replayed"] == "true"
            expect(self.notice).to_contain_text("已重放原请求")
            assert retry.request.headers["idempotency-key"] == result.request.headers["idempotency-key"]
            assert retry.request.post_data == result.request.post_data
            expect(self.detail.locator("tbody tr")).to_have_count(2)
            expect(self.page.locator(".listHead b")).to_have_text(f"共 {before + 1} 单")
            self.download_quote()
        decision = self.perform('[data-act="submit"]', "submit").json()
        assert decision["output"]["status"] == status
        assert decision["record"]["data"]["limit_cents"] == limit
        return receipt["id"]

    def act_preset(self, total):
        self.click(f'[data-total="{total}"]')

    def select(self, record_id):
        self.click(f'[data-id="{record_id}"]')
        expect(self.detail).to_contain_text(BATCH)
        expect(self.detail.locator("tbody tr")).to_have_count(2)

    def approve(self, action):
        result = self.perform(f'[data-act="{action}"]', action)
        assert result.json()["output"]["status"] == "approved"
        expect(self.detail.locator(".entry")).to_have_count(2)

    def close(self):
        self.logout()
        self.page.close()


def check_sheet(browser, sheet):
    page = browser.new_page()
    page.goto(sheet.resolve().as_uri())
    accounts = {"buyer": "buyer", "manager": "manager", "reviewer": "reviewer",
                "buyer_manager": "lead", "rule_admin": "rules", "viewer": "viewer"}
    anchors = page.locator('a[href^="http://127.0.0.1:8196/"]')
    expect(anchors).to_have_count(len(accounts))
    for role, account in accounts.items():
        link = page.locator(f'a[href="{BASE}/#role={role}"]')
        block = link.locator("xpath=ancestor::details")
        if not link.is_visible():
            block.locator("summary").click()
        with page.context.expect_page() as opened:
            link.click()
        login = opened.value
        expect(login.locator("[name=login]")).to_have_value(account + "@example.com")
        expect(login.locator("[name=password]")).to_have_value("")
        expect(login.locator("#work")).to_be_hidden()
        assert login.evaluate("window.opener === null && !document.referrer")
        login.close()
    page.close()
    print("PASS  six local role shortcuts without credentials or automatic login", flush=True)


def initial(browser):
    ui = Review(browser)
    ui.picture("login")
    ui.page.fill("[name=password]", "wrong")
    ui.click("#login button")
    expect(ui.page.locator("#loginError")).not_to_be_empty()
    expect(ui.page.locator("#work")).to_be_hidden()
    ui.publish(500000)
    ui.login("buyer")
    if ui.page.locator('[data-act="next"]').is_visible():
        ui.act("next")
        expect(ui.page.locator(".pager")).to_contain_text("第 2 页")
        ui.act("prev")
    low = ui.submit("青禾文具", 500000, "pending_review", replay=True)
    high = ui.submit("行远设备", 500001, "pending_manager")
    ui.denied("unauthorized", "approve")
    old = ui.submit("华清办公", 600000, "pending_manager")
    ui.login("reviewer")
    ui.select(high)
    ui.denied("wrong", "review", "purchase.wrong_approver")
    ui.select(low)
    ui.approve("review")
    ui.login("manager")
    ui.page.select_option("#filter", "pending_manager")
    ui.idle()
    expect(ui.page.locator(f'[data-id="{low}"]')).to_have_count(0)
    ui.select(high)
    ui.approve("approve")
    ui.login("lead")
    own = ui.submit("云松电子", 600000, "pending_manager")
    ui.denied("self", "approve", "purchase.self_approval")
    ui.picture("denied")
    ui.login("viewer")
    with ui.page.expect_response(BASE + "/api/records/purchase?*") as rows, \
            ui.page.expect_response(BASE + "/api/records/purchase/items/" + own) as detail:
        ui.select(own)
    for row in rows.value.json()["items"] + [detail.value.json()]:
        assert {"limit_cents", "rule_version", "quote"}.isdisjoint(row["data"])
    assert detail.value.json()["data"]["status"] == "pending_manager"
    expect(ui.detail).to_contain_text("当前列表与详情均未返回")
    ui.select(low)
    expect(ui.detail.locator('[data-act="quote"]')).to_have_count(0)
    ui.click("#guide summary")
    ui.denied("readonly", "open_draft")
    ui.picture("viewer-mobile", 390)
    ui.publish(800000)
    ui.picture("rules")
    ui.close()
    print("PASS  amount boundary, lost response, replay, roles, field visibility and rule change", flush=True)
    return low, old


def after_restart(browser, low, old):
    ui = Review(browser)
    ui.login("rules")
    ui.denied("stale", "publish_rule", "purchase.rule_conflict", 409)
    ui.login("buyer")
    ui.click("#guide summary")
    ui.denied("forbiddenRule", "publish_rule")
    ui.select(low)
    expect(ui.detail).to_contain_text("已通过")
    ui.download_quote()
    expect(ui.detail).to_contain_text("提交时门槛 ¥5,000.00")
    ui.select(old)
    expect(ui.detail.locator(".tag")).to_have_text("待经理审批")
    expect(ui.detail).to_contain_text("提交时门槛 ¥5,000.00")
    ui.picture("old-order")
    fresh = ui.submit("华清办公", 600000, "pending_review", limit=800000)
    assert fresh != old
    ui.login("reviewer")
    ui.select(old)
    ui.denied("wrong", "review", "purchase.wrong_approver")
    ui.select(fresh)
    ui.approve("review")
    ui.picture("approved")
    ui.login("manager")
    ui.select(old)
    ui.approve("approve")
    ui.publish(500000)
    ui.close()
    print("PASS  restart, old and new routes, stale and unauthorized publication", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--sheet", type=Path, help="Local procurement QA HTML file from Plane")
    options = parser.parse_args()
    os.umask(0o077)
    with sync_playwright() as playwright:
        chrome = playwright.chromium.launch(channel="chrome", headless=True)
        with host():
            if options.sheet:
                check_sheet(chrome, options.sheet)
            previous = initial(chrome)
        with host():
            after_restart(chrome, *previous)
        chrome.close()
