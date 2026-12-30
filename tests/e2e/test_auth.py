"""
Test authentication flow for FLZX.
Tests login, logout, session management, and protected routes.
"""

import pytest
from playwright.sync_api import Page, Route, expect

from utils.api_client import TestUser
from pages import LoginPage, DashboardPage


TURNSTILE_SCRIPT = "https://challenges.cloudflare.com/turnstile/v0/api.js*"


@pytest.fixture
def turnstile_logins(page: Page) -> list[str]:
    """Exercise the real login UI without a live widget or a configured backend."""
    submitted = []

    def api(route: Route):
        request = route.request
        data, code = None, 0
        if request.url.endswith("/captcha/check"):
            data = 1
        elif request.url.endswith("/public/config/get"):
            name = request.post_data_json["name"]
            data = {"name": name, "value": "test-site" if name == "cloudflare_site_key" else ""}
        elif request.url.endswith("/user/login"):
            submitted.append(request.post_data_json["captchaId"])
            code = -1  # Simulate incorrect credentials after consuming the response.
        route.fulfill(json={"code": code, "data": data, "msg": "", "ts": 0})

    sdk = """
        let sequence = 0;
        window.turnstile = {
          render(container, options) {
            const button = document.createElement("button");
            button.type = "button";
            button.textContent = "完成测试验证";
            button.onclick = () => {
              button.disabled = true;
              options.callback("test-" + ++sequence);
            };
            container.append(button);
            return "test-widget";
          },
          remove() {}
        };
        const onloadName = new URL(document.currentScript.src).searchParams.get("onload");
        window[onloadName]?.();
    """
    page.route("**/api/v1/**", api)
    page.route(TURNSTILE_SCRIPT, lambda route: route.fulfill(content_type="application/javascript", body=sdk))
    return submitted


@pytest.mark.e2e
class TestAuthentication:
    """Authentication E2E tests."""

    def test_login_page_loads(self, page: Page, frontend_url: str):
        """Test that login page loads correctly."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()

        expect(page).to_have_url(f"{frontend_url}/")
        expect(login_page.username_input).to_be_visible()
        expect(login_page.password_input).to_be_visible()
        expect(login_page.login_button).to_be_visible()

    def test_turnstile_waits_for_manual_login(self, page: Page, frontend_url: str, turnstile_logins: list[str]):
        login = LoginPage(page, frontend_url)
        login.goto()
        verify = page.get_by_role("button", name="完成测试验证")
        expect(verify).to_be_visible()
        expect(login.login_button).to_be_disabled()
        login.username_input.fill("test-user")
        login.password_input.fill("test-password")
        login.password_input.press("Enter")
        verify.click()
        expect(login.login_button).to_be_enabled()
        assert turnstile_logins == []

        with page.expect_response("**/api/v1/user/login"):
            login.login_button.click()
        expect(login.login_button).to_be_disabled()
        expect(verify).to_be_enabled()
        assert turnstile_logins == ["test-1"]
        verify.click()
        expect(login.login_button).to_be_enabled()
        with page.expect_response("**/api/v1/user/login"):
            login.password_input.press("Enter")
        expect(login.login_button).to_be_disabled()
        assert turnstile_logins == ["test-1", "test-2"]

    def test_turnstile_script_retry_keeps_inputs(self, page: Page, frontend_url: str, turnstile_logins: list[str]):
        page.route(TURNSTILE_SCRIPT, lambda route: route.abort(), times=1)
        login = LoginPage(page, frontend_url)
        login.goto()
        login.username_input.fill("test-user")
        login.password_input.fill("test-password")
        expect(login.login_button).to_be_disabled()
        page.get_by_role("button", name="重试").click()
        page.get_by_role("button", name="完成测试验证").click()
        expect(login.login_button).to_be_enabled()
        expect(login.username_input).to_have_value("test-user")
        expect(login.password_input).to_have_value("test-password")
        assert turnstile_logins == []

    def test_totp_autofill_and_recovery_use_distinct_fields(self, page: Page, frontend_url: str):
        """Password managers must see a fresh code field, not a repurposed password field."""
        factors = []

        def api(route: Route):
            request = route.request
            data, code = None, 0
            if request.url.endswith("/captcha/check"):
                data = 0
            elif request.url.endswith("/user/login"):
                data = {"requireTotp": True, "challenge": "test-challenge", "expiresIn": 180}
            elif request.url.endswith("/user/login/totp"):
                factors.append(request.post_data_json)
                code = -1  # Keep the challenge open to try the recovery-code alternative.
            route.fulfill(json={"code": code, "data": data, "msg": "", "ts": 0})

        page.route("**/api/v1/**", api)
        login = LoginPage(page, frontend_url)
        login.goto()
        expect(login.username_input).to_have_attribute("autocomplete", "username")
        expect(login.password_input).to_have_attribute("autocomplete", "current-password")
        assert login.password_input.evaluate("el => el.form?.method === 'post' && !!el.id && !!el.name")
        credentials = login.password_input.evaluate_handle("el => [el.form, ...el.form.elements]")
        login.username_input.fill("test-user")
        login.password_input.fill("test-password")
        page.get_by_role("button", name="登录", exact=True).click()

        otp = page.locator('input[autocomplete="one-time-code"]:visible')
        expect(otp).to_have_count(1)
        expect(otp).to_have_attribute("type", "text")
        expect(otp).to_have_attribute("inputmode", "numeric")
        expect(otp).to_have_attribute("maxlength", "6")
        assert otp.evaluate("""(el, old) => el.id && el.name && el.form?.method === "post"
            && !old.includes(el) && !old.includes(el.form)""", credentials)
        expect(login.password_input).to_be_hidden()
        expect(otp).to_be_focused()
        expect(page.locator('#two-factor-form input[autocomplete="username"]')).to_have_value("test-user")
        # Some password managers write the DOM value without a React change event.
        otp.evaluate('el => { el.value = "012345" }')
        expect(otp).to_have_value("012345")
        assert not factors
        with page.expect_response("**/api/v1/user/login/totp"):
            otp.press("Enter")
        assert factors == [{"challenge": "test-challenge", "code": "012345"}]

        otp_node = otp.element_handle()
        page.get_by_role("button", name="使用恢复码").click()
        recovery = page.locator('input[name="recovery-code"]:visible')
        expect(recovery).to_be_focused()
        assert recovery.evaluate("(el, previous) => el !== previous", otp_node)
        recovery_code = "ABCDEF-GHJKLM-NPQRST-UVWXYZ"
        recovery.fill(recovery_code)
        expect(recovery).to_have_value(recovery_code)
        assert len(factors) == 1
        with page.expect_response("**/api/v1/user/login/totp"):
            page.get_by_role("button", name="验证并登录").click()
        assert factors[1:] == [{"challenge": "test-challenge", "code": recovery_code}]
        page.get_by_role("button", name="使用动态验证码").click()
        expect(otp).to_be_focused()
        expect(otp).to_be_empty()
        otp.evaluate("""(el, text) => {
            const data = new DataTransfer();
            data.setData("text/plain", text);
            el.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: data }));
        }""", recovery_code)
        expect(recovery).to_be_focused()
        expect(recovery).to_have_value(recovery_code)
        assert len(factors) == 2
        page.get_by_role("button", name="返回密码登录").click()
        expect(login.username_input).to_have_value("test-user")
        expect(login.password_input).to_be_visible()
        expect(login.password_input).to_be_empty()

    def test_login_with_valid_credentials_redirects_to_change_password(self, page: Page, frontend_url: str):
        """Test successful login with default credentials redirects to change-password."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()

        result = login_page.login(*TestUser.DEFAULT_ADMIN)
        assert result, "Login should succeed with valid credentials"

        assert "/change-password" in page.url

    def test_login_with_invalid_credentials(self, page: Page, frontend_url: str):
        """Test login fails with invalid credentials."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()

        result = login_page.login("invalid_user", "invalid_password")
        assert not result, "Login should fail with invalid credentials"

        expect(page).to_have_url(f"{frontend_url}/")

    def test_login_with_empty_username(self, page: Page, frontend_url: str):
        """Test login validation for empty username."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()

        login_page.password_input.fill("some_password")
        login_page.login_button.click()

        page.wait_for_timeout(500)

        expect(page).to_have_url(f"{frontend_url}/")

    def test_login_with_empty_password(self, page: Page, frontend_url: str):
        """Test login validation for empty password."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()

        login_page.username_input.fill("some_user")
        login_page.login_button.click()

        page.wait_for_timeout(500)

        expect(page).to_have_url(f"{frontend_url}/")

    def test_protected_route_redirects_to_login(self, page: Page, frontend_url: str):
        """Test that protected routes redirect to login when not authenticated."""
        page.goto(f"{frontend_url}/dashboard")
        page.wait_for_load_state("networkidle")

        expect(page).to_have_url(f"{frontend_url}/")

    def test_session_persists_on_refresh(self, page: Page, frontend_url: str):
        """Test that session persists after page refresh."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()
        login_page.login(*TestUser.DEFAULT_ADMIN)

        assert "/change-password" in page.url

        page.reload()
        page.wait_for_load_state("networkidle")

        assert "/change-password" in page.url

    def test_logout_clears_session(self, page: Page, frontend_url: str):
        """Test that logout clears the session."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()
        login_page.login(*TestUser.DEFAULT_ADMIN)

        assert "/change-password" in page.url

        assert page.evaluate("localStorage.getItem('token')") is None
        assert page.evaluate("sessionStorage.getItem('token')") is None
        assert "__Host-flzx=" not in page.evaluate("document.cookie")
        result = page.evaluate("""async () => {
            const res = await fetch('/api/v1/session/logout', {
              method: 'POST',
              headers: {'Content-Type': 'application/json', 'X-FLZX-Browser': '1'},
              body: '{}',
            });
            return (await res.json()).code;
        }""")
        assert result == 0

        page.goto(f"{frontend_url}/dashboard")
        page.wait_for_load_state("networkidle")

        expect(page).to_have_url(f"{frontend_url}/")


@pytest.mark.e2e
@pytest.mark.auth
class TestPasswordChange:
    """Password change E2E tests."""

    def test_password_change_page_accessible(self, page: Page, frontend_url: str):
        """Test that password change page is accessible after login with default password."""
        login_page = LoginPage(page, frontend_url)
        login_page.goto()
        login_page.login(*TestUser.DEFAULT_ADMIN)

        assert "/change-password" in page.url
