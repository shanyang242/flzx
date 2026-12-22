"""
API client for FLZX backend testing.
"""

import json
import os
from typing import Any, Optional

from playwright.sync_api import APIRequestContext


class APIClient:
    """API client for FLZX backend."""

    def __init__(self, context: APIRequestContext):
        self.context = context

    def _request(
        self, method: str, endpoint: str, data: Optional[dict] = None, params: Optional[dict] = None
    ) -> dict[str, Any]:
        """Make HTTP request."""
        response = self.context.fetch(
            "/api/v1/" + endpoint.lstrip("/"),
            method=method,
            data=data,
            params=params,
            max_redirects=0,
            timeout=30_000,
        )
        try:
            return response.json()
        except json.JSONDecodeError:
            return {"code": -1, "msg": "Invalid JSON response", "data": None}
        finally:
            response.dispose()

    def get(self, endpoint: str, params: Optional[dict] = None) -> dict[str, Any]:
        """GET request."""
        return self._request("GET", endpoint, params=params)

    def post(self, endpoint: str, data: Optional[dict] = None) -> dict[str, Any]:
        """POST request."""
        return self._request("POST", endpoint, data=data)

    def put(self, endpoint: str, data: Optional[dict] = None) -> dict[str, Any]:
        """PUT request."""
        return self._request("PUT", endpoint, data=data)

    def delete(self, endpoint: str, data: Optional[dict] = None) -> dict[str, Any]:
        """DELETE request."""
        return self._request("DELETE", endpoint, data=data)

    def login(self, username: str, password: str, captcha_id: str = "") -> dict[str, Any]:
        """The isolated Playwright context manages the session cookie."""
        return self.post(
            "/user/login",
            {"username": username, "password": password, "captchaId": captcha_id},
        )

    def logout(self):
        """Revoke this session on the server."""
        return self.post("/session/logout", {})

    def is_authenticated(self) -> bool:
        return self.post("/session/current", {}).get("code") == 0

    def check_captcha(self) -> bool:
        """Check if captcha is enabled."""
        response = self.post("/captcha/check")
        return response.get("data") == 1

    def get_config(self, name: str) -> Optional[str]:
        """Get config value by name."""
        response = self.post("/config/get", {"name": name})
        if response.get("code") == 0 and response.get("data"):
            return response["data"].get("value")
        return None

    def set_config(self, name: str, value: str) -> bool:
        """Set config value."""
        response = self.post("/config/update-single", {"name": name, "value": value})
        return response.get("code") == 0

    def list_nodes(self) -> list[dict]:
        """List all nodes."""
        response = self.post("/node/list")
        if response.get("code") == 0:
            return response.get("data", [])
        return []

    def create_node(
        self,
        name: str,
        address: str,
        port: int = 8433,
        secret: str = "",
        remark: str = "",
    ) -> dict[str, Any]:
        """Create a new node."""
        return self.post(
            "/node/create",
            {
                "name": name,
                "address": address,
                "port": port,
                "secret": secret,
                "remark": remark,
            },
        )

    def delete_node(self, node_id: int) -> dict[str, Any]:
        """Delete node."""
        return self.post("/node/delete", {"id": node_id})

    def list_tunnels(self) -> list[dict]:
        """List all tunnels."""
        response = self.post("/tunnel/list")
        if response.get("code") == 0:
            return response.get("data", [])
        return []

    def create_tunnel(
        self,
        name: str,
        node_id: int,
        port: int = 0,
        remark: str = "",
        **kwargs,
    ) -> dict[str, Any]:
        """Create a new tunnel."""
        data = {
            "name": name,
            "nodeId": node_id,
            "port": port,
            "remark": remark,
            **kwargs,
        }
        return self.post("/tunnel/create", data)

    def delete_tunnel(self, tunnel_id: int) -> dict[str, Any]:
        """Delete tunnel."""
        return self.post("/tunnel/delete", {"id": tunnel_id})

    def list_forwards(self) -> list[dict]:
        """List all forwards."""
        response = self.post("/forward/list")
        if response.get("code") == 0:
            return response.get("data", [])
        return []

    def create_forward(
        self,
        name: str,
        tunnel_id: int,
        remote_addr: str,
        in_port: int = 0,
        **kwargs,
    ) -> dict[str, Any]:
        """Create a new forward."""
        data = {
            "name": name,
            "tunnelId": tunnel_id,
            "remoteAddr": remote_addr,
            "inPort": in_port,
            **kwargs,
        }
        return self.post("/forward/create", data)

    def delete_forward(self, forward_id: int) -> dict[str, Any]:
        """Delete forward."""
        return self.post("/forward/delete", {"id": forward_id})


class TestUser:
    """Credentials for the disposable test database only."""

    DEFAULT_ADMIN = (os.getenv("E2E_ADMIN_USER", "admin_user"), os.getenv("E2E_ADMIN_PASSWORD", ""))
