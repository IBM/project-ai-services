"""LOCAL DEVELOPMENT ONLY (Tilt): run a service with authentication off, as there is no catalog.

Usage: DEV_APP=similarity.app:app uvicorn --app-dir hack/tilt dev_app:app
"""

import importlib
import os

from common.auth import Principal, TokenVerifier, set_verifier
from common.auth.config import AuthConfig
from common.auth.middleware import AuthMiddleware

_module, _, _attr = os.environ["DEV_APP"].partition(":")
_audience = _module.split(".")[0]
_principal = Principal("local-dev", "local", "user", _audience, frozenset({"admin"}), "local-dev")


async def _allow_all(self, scope, receive, send):
    if scope["type"] == "http":
        scope.setdefault("state", {})["principal"] = _principal
    await self.app(scope, receive, send)


AuthMiddleware.__call__ = _allow_all

_verifier = TokenVerifier(AuthConfig(jwks_url="http://localhost/jwks", audience=_audience))
_verifier.jwks.check = lambda: _ready()


async def _ready():
    return None


set_verifier(_verifier)
app = getattr(importlib.import_module(_module), _attr or "app")
