"""Exercise the real user dialog with controlled, out-of-order API replies."""

import re

from playwright.sync_api import Page, Route, expect


def grant(user_id: int):
    name = "Alice 专用" if user_id == 2 else "Bob 专用"
    return {"id": user_id * 10 + 1, "userId": user_id, "tunnelId": user_id, "tunnelName": name, "status": 1}


def mock_users(page: Page, frontend_url: str):
    writes: list[tuple[str, dict]] = []
    users = [
        {"id": uid, "user": name, "tunnelIds": [uid], "status": 1, "inFlow": 0, "outFlow": 0}
        for uid, name in [(2, "alice"), (3, "bob")]
    ]
    data = {
        "session/current": {"userId": 1, "role_id": 0, "name": "admin", "expiresAt": 4102444800000},
        "user/list": users,
        "tunnel/list": [{"id": uid, "name": grant(uid)["tunnelName"]} for uid in (2, 3)],
    }

    def handle(route: Route):
        path = route.request.url.split("/api/v1/")[1]
        result = data.get(path, {})
        if path == "tunnel/user/list":
            result = [grant(route.request.post_data_json["userId"])]
        elif path.startswith("tunnel/user/") or path == "user/reset":
            writes.append((path, route.request.post_data_json))
        route.fulfill(json={"code": 0, "msg": "", "data": result})

    page.route("**/api/v1/**", handle)
    page.goto(f"{frontend_url}/user")
    return writes


def hold_next(page: Page, path: str = "tunnel/user/list"):
    pending: list[Route] = []
    page.route(f"**/api/v1/{path}", lambda route: pending.append(route), times=1)

    def reply(data):
        (route,) = pending
        with page.expect_event("requestfinished", predicate=lambda req: req == route.request):
            route.fulfill(json={"code": -2 if data is None else 0, "msg": "", "data": data})
        # Let the response handler and React run before checking for stale UI.
        page.evaluate("() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))")
        return route.request.post_data_json

    return reply


def open_permissions(page: Page, name: str):
    page.locator("main .list-row").filter(has_text=name).click()
    with page.expect_request("**/api/v1/tunnel/user/list"):
        page.get_by_role("button", name="隧道权限", exact=True).click()
    dialog = page.get_by_role("dialog").filter(has_text=f"隧道权限管理 · {name}")
    expect(dialog).to_be_visible()
    return dialog


def test_failed_switch_clears_actions_and_retry_targets_current_user(page: Page, frontend_url: str):
    writes = mock_users(page, frontend_url)
    alice = open_permissions(page, "alice")
    alice.get_by_role("button", name="编辑", exact=True).click()
    alice.get_by_role("button", name="关闭", exact=True).click()

    reply = hold_next(page)
    bob = open_permissions(page, "bob")
    actions = bob.get_by_role("button", name=re.compile("分配隧道|编辑|保存修改|重置隧道流量|移除权限"))
    expect(actions).to_have_count(0)
    assert reply(None) == {"userId": 3}
    expect(bob).not_to_contain_text("Alice 专用")
    expect(actions).to_have_count(0)
    expect(bob).to_contain_text("加载隧道权限失败")
    bob.get_by_role("button", name="重试").click()
    expect(bob).to_contain_text("Bob 专用")
    bob.get_by_role("button", name="移除权限").click()
    confirm = page.get_by_role("dialog").filter(has_text="确认移除")
    expect(confirm).to_contain_text("bob")
    expect(confirm).to_contain_text("Bob 专用")
    page.route("**/api/v1/tunnel/user/list", lambda route: route.fulfill(json={"code": 0, "data": []}), times=1)
    confirm.get_by_role("button", name="确认移除").click()
    expect(bob).to_contain_text("暂未分配任何隧道权限")
    assert writes == [("tunnel/user/remove", {"id": 31})]


def test_late_user_reply_cannot_replace_permissions(page: Page, frontend_url: str):
    writes = mock_users(page, frontend_url)
    reply = hold_next(page)
    open_permissions(page, "alice").get_by_role("button", name="关闭", exact=True).click()
    bob = open_permissions(page, "bob")
    expect(bob).to_contain_text("Bob 专用")
    assert reply([grant(2)]) == {"userId": 2}
    expect(bob).to_contain_text("Bob 专用")
    expect(bob).not_to_contain_text("Alice 专用")
    with page.expect_request("**/api/v1/tunnel/user/list"):
        bob.get_by_role("button", name="重置隧道流量").click()
    assert writes == [("user/reset", {"id": 31, "type": 2})]


def test_reopening_same_user_ignores_old_failure_and_rejects_wrong_owner(page: Page, frontend_url: str):
    writes = mock_users(page, frontend_url)
    old_reply = hold_next(page)
    open_permissions(page, "alice")
    page.keyboard.press("Escape")
    new_reply = hold_next(page)
    alice = open_permissions(page, "alice")
    old_reply(None)
    expect(alice).to_contain_text("正在加载")
    new_reply([grant(3)])
    expect(alice).to_contain_text("加载隧道权限失败")
    expect(alice).not_to_contain_text("Bob 专用")
    expect(alice.get_by_role("button", name="重置隧道流量")).to_have_count(0)
    assert not writes


def test_late_save_cannot_close_or_refresh_another_users_editor(page: Page, frontend_url: str):
    writes = mock_users(page, frontend_url)
    saved = hold_next(page, "tunnel/user/update")
    alice = open_permissions(page, "alice")
    alice.get_by_role("button", name="编辑", exact=True).click()
    with page.expect_request("**/api/v1/tunnel/user/update"):
        alice.get_by_role("button", name="保存修改").click()
    alice.get_by_role("button", name="关闭", exact=True).click()

    bob = open_permissions(page, "bob")
    bob.get_by_role("button", name="编辑", exact=True).click()
    assert saved({})["id"] == 21
    save = bob.get_by_role("button", name="保存修改")
    expect(save).to_be_enabled()
    with page.expect_request("**/api/v1/tunnel/user/list") as refresh:
        save.click()
    assert refresh.value.post_data_json == {"userId": 3}
    assert [(path, body["id"]) for path, body in writes] == [("tunnel/user/update", 31)]


def test_new_assignment_does_not_reuse_previous_users_draft(page: Page, frontend_url: str):
    writes = mock_users(page, frontend_url)
    alice = open_permissions(page, "alice")
    alice.get_by_role("button", name="分配隧道").click()
    alice.get_by_role("combobox", name="选择隧道").select_option("3")
    alice.get_by_role("button", name="关闭", exact=True).click()

    bob = open_permissions(page, "bob")
    bob.get_by_role("button", name="分配隧道").click()
    select = bob.get_by_role("combobox", name="选择隧道")
    expect(select).to_have_value("")
    select.select_option("2")
    with page.expect_request("**/api/v1/tunnel/user/list"):
        bob.get_by_role("button", name="确认分配").click()
    assert [(path, body["userId"], body["tunnelId"]) for path, body in writes] == [("tunnel/user/assign", 3, 2)]
