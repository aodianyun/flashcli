"""Gated-route classification and the request-scoped admission middleware.

Standard inference routes are host-owned: their handlers call the inference gate
directly. A bundle may override one through ``register_routes(app)``; that
override owns parsing/SSE/error shape but must keep the standard route's
admission class. Custom routes are bundle-owned: ``register_routes`` may declare
one as gated, and the host then treats it like a standard inference route.

The middleware below gates only the request-scoped routes the host learned about
(overridden standard routes and declared custom routes). Host-owned routes keep
gating inside their handlers, so nothing is gated twice. Job-scoped custom
routes are not middleware-gated: their worker holds the slot through
``app.state.inference_gate.submit_background`` for the whole job.

Declared custom routes must be literal ``(method, path)`` pairs registered as
Starlette ``APIRoute`` objects; path templates, wildcards, and routes served
from a ``Mount`` are rejected at startup because matching is a literal scope
comparison.
"""

from __future__ import annotations

import json
import logging
import uuid
from dataclasses import dataclass
from typing import Any, Iterable

log = logging.getLogger(__name__)

# Standard HTTP routes that hold an inference slot (see bundle_serve_protocols
# §4). WebSocket realtime is gated per response by its own handler. Metadata
# routes (count_tokens, model/job reads) are deliberately absent.
GATED_STANDARD_METHODS: frozenset[tuple[str, str]] = frozenset(
    {
        ("POST", "/v1/chat/completions"),
        ("POST", "/v1/completions"),
        ("POST", "/v1/responses"),
        ("POST", "/v1/messages"),
        ("POST", "/v1/embeddings"),
        ("POST", "/v1/moderations"),
        ("POST", "/v1/audio/transcriptions"),
        ("POST", "/v1/audio/translations"),
        ("POST", "/v1/audio/speech"),
        ("POST", "/v1/images/generations"),
        ("POST", "/v1/images/edits"),
        ("POST", "/v1/images/variations"),
        ("POST", "/v1/videos"),
        ("POST", "/v1/audios"),
        ("POST", "/v1/music"),
    }
)

_VALID_HOLDS = frozenset({"request", "job"})


@dataclass(frozen=True)
class GatedRoute:
    method: str
    path: str
    hold: str = "request"


def parse_declared_routes(raw: Any) -> list[GatedRoute]:
    """Parse the value returned by ``ServeEngine.register_routes``.

    Accepted forms: ``None``; an iterable of ``(method, path)`` tuples; or
    ``(method, path, hold)`` tuples with ``hold`` equal to ``request`` or
    ``job``. Invalid entries fail startup instead of silently dropping a gate.
    """
    if raw is None:
        return []
    if isinstance(raw, (str, bytes)) or not isinstance(raw, Iterable):
        raise ValueError(
            "register_routes() must return None or a list of "
            "(method, path[, hold]) tuples"
        )
    routes: list[GatedRoute] = []
    for item in raw:
        parts = tuple(item) if isinstance(item, Iterable) and not isinstance(item, str) else ()
        if len(parts) not in (2, 3):
            raise ValueError(
                "gated route must be (method, path) or (method, path, hold)"
            )
        method = str(parts[0]).strip().upper()
        path = str(parts[1]).strip()
        hold = str(parts[2]).strip().lower() if len(parts) == 3 else "request"
        if not method or not path.startswith("/"):
            raise ValueError(f"invalid gated route: {item!r}")
        # Match is a literal (method, path) comparison on the concrete ASGI
        # scope, so a template would be published to /health but never gated.
        if "{" in path or "}" in path or "*" in path:
            raise ValueError(
                f"gated route {method} {path} must be a literal path; "
                "path templates and wildcards are not supported"
            )
        if hold not in _VALID_HOLDS:
            raise ValueError(
                f"invalid hold {hold!r} for {method} {path}; use request or job"
            )
        routes.append(GatedRoute(method=method, path=path, hold=hold))
    return routes


def collect_overridden_standard(
    before: list[Any],
    after: list[Any],
) -> set[tuple[str, str]]:
    """Return standard gated routes that ``register_routes`` overrode."""
    seen = {id(route) for route in before}
    found: set[tuple[str, str]] = set()
    for route in after:
        if id(route) in seen:
            continue
        path = getattr(route, "path", None)
        methods = getattr(route, "methods", None) or ()
        for method in methods:
            key = (str(method).upper(), str(path))
            if key in GATED_STANDARD_METHODS:
                found.add(key)
    return found


def validate_declared_routes(app: Any, routes: list[GatedRoute]) -> None:
    """Fail startup when a declared route was not actually registered."""
    registered: set[tuple[str, str]] = set()
    for route in getattr(app, "routes", ()):
        path = getattr(route, "path", None)
        for method in getattr(route, "methods", None) or ():
            registered.add((str(method).upper(), str(path)))
    missing = [route for route in routes if (route.method, route.path) not in registered]
    if missing:
        detail = ", ".join(f"{route.method} {route.path}" for route in missing)
        raise ValueError(
            "register_routes() declared gated routes that were not registered: "
            f"{detail}"
        )


def gated_route_payload(routes: Iterable[tuple[str, str]]) -> list[dict[str, str]]:
    return [
        {"method": method, "path": path}
        for method, path in sorted(routes, key=lambda item: (item[1], item[0]))
    ]


# Host-owned routes that a bundle may not shadow. Standard inference routes may
# be overridden through register_routes, but these base/control routes carry the
# host contract (health admission snapshot, model list, job subroutes).
_HOST_OWNED_EXACT = frozenset({"/health", "/v1/models"})
_HOST_OWNED_PREFIXES = (
    "/v1/models/",
    "/v1/responses/",
    "/v1/videos/",
    "/v1/audios/",
    "/v1/music/",
)


def host_owned_path(path: str) -> bool:
    return path in _HOST_OWNED_EXACT or any(path.startswith(p) for p in _HOST_OWNED_PREFIXES)


def strip_host_owned_routes(app: Any, before: list[Any]) -> list[str]:
    """Remove host-owned routes registered by a bundle.

    The host mounts its base routes after ``register_routes``; a custom
    ``/health`` would otherwise win route matching and hide the admission
    snapshot from flashserver. Keep compatibility (ignore the bundle route)
    instead of failing an older bundle at startup, and report it once.
    """
    before_ids = {id(route) for route in before}
    removed: list[str] = []
    kept: list[Any] = []
    for route in list(getattr(app, "routes", ())):
        if id(route) in before_ids:
            kept.append(route)
            continue
        path = getattr(route, "path", None)
        if path and host_owned_path(str(path)):
            removed.append(str(path))
            continue
        kept.append(route)
    if removed:
        app.router.routes[:] = kept
    return removed


def _header(scope: dict[str, Any], name: str) -> str | None:
    target = name.lower().encode()
    for key, value in scope.get("headers", ()):
        if key.lower() == target:
            try:
                return value.decode()
            except UnicodeDecodeError:
                return None
    return None


class InFlightMiddleware:
    """Count in-flight requests for the host's explicit idle state.

    The host's idle decision must include work that does not take an inference
    slot (metadata routes, undeclared custom paths, uploads). While draining,
    only health and the drain/resume control endpoints stay available.
    """

    _EXEMPT = frozenset(
        {"/health", "/__flashcli/drain", "/__flashcli/resume"}
    )

    def __init__(self, app: Any, *, gate: Any) -> None:
        self.app = app
        self.gate = gate

    async def __call__(self, scope: dict[str, Any], receive: Any, send: Any) -> None:
        if scope.get("type") == "websocket":
            # A realtime session keeps the model alive even while no response is
            # running; it holds a connection, not an inference slot.
            if self.gate.state == "draining":
                # ASGI servers reject a pre-accept close with HTTP 403, so accept
                # first and then send the documented 1013 close code.
                await send({"type": "websocket.accept"})
                await send({"type": "websocket.close", "code": 1013})
                return
            self.gate.enter_request()
            try:
                await self.app(scope, receive, send)
            finally:
                self.gate.exit_request()
            return
        if scope.get("type") != "http":
            await self.app(scope, receive, send)
            return
        path = str(scope.get("path", ""))
        if path in self._EXEMPT or path.startswith("/v1/models"):
            await self.app(scope, receive, send)
            return
        if self.gate.state == "draining":
            request_id = _header(scope, "x-request-id") or uuid.uuid4().hex[:12]
            log.warning(
                "← %s %s | id=%s | status=503 draining",
                scope.get("method", ""),
                path,
                request_id,
            )
            await _send_draining(send, request_id)
            return
        state = scope.get("state")
        if not isinstance(state, dict):
            state = {}
            scope["state"] = state
        state["in_flight_counted"] = True
        self.gate.enter_request()
        try:
            await self.app(scope, receive, send)
        finally:
            self.gate.exit_request()


async def _send_draining(send: Any, request_id: str) -> None:
    body = json.dumps(
        {
            "error": {
                "message": "the serve host is draining",
                "type": "server_busy",
                "param": None,
                "code": "draining",
            }
        }
    ).encode()
    await send(
        {
            "type": "http.response.start",
            "status": 503,
            "headers": [
                (b"content-type", b"application/json"),
                (b"retry-after", b"1"),
                (b"x-request-id", request_id.encode()),
            ],
        }
    )
    await send({"type": "http.response.body", "body": body})


class GatedRoutesMiddleware:
    """Acquire a slot for one request and release it when the response ends.

    The pure-ASGI form keeps the slot across an SSE stream and any background
    task the response runs, matching the host-owned routes.
    """

    def __init__(
        self,
        app: Any,
        *,
        gate: Any,
        routes: set[tuple[str, str]],
    ) -> None:
        self.app = app
        self.gate = gate
        self.routes = routes

    async def __call__(self, scope: dict[str, Any], receive: Any, send: Any) -> None:
        if scope.get("type") != "http":
            await self.app(scope, receive, send)
            return
        method = str(scope.get("method", "")).upper()
        path = str(scope.get("path", ""))
        if (method, path) not in self.routes:
            await self.app(scope, receive, send)
            return

        from flashcli_bundle.infer.serve.inference import (
            BUSY_MESSAGE,
            QUEUE_FULL_MESSAGE,
            GpuBusyError,
            GpuQueueFullError,
        )

        request_id = (
            (scope.get("state") or {}).get("request_id")
            or _header(scope, "x-request-id")
            or "http"
        )
        try:
            await self.gate.acquire(request_id)
        except GpuQueueFullError:
            await _send_error(send, request_id, 429, "queue_full", QUEUE_FULL_MESSAGE)
            return
        except GpuBusyError:
            await _send_error(send, request_id, 429, "rate_limit_exceeded", BUSY_MESSAGE)
            return
        try:
            await self.app(scope, receive, send)
        finally:
            self.gate.release(request_id)


async def _send_error(
    send: Any,
    request_id: str,
    status: int,
    code: str,
    message: str,
) -> None:
    body = json.dumps(
        {
            "error": {
                "message": message,
                "type": "rate_limit_error",
                "param": None,
                "code": code,
            }
        }
    ).encode()
    await send(
        {
            "type": "http.response.start",
            "status": status,
            "headers": [
                (b"content-type", b"application/json"),
                (b"retry-after", b"5"),
                (b"x-request-id", request_id.encode()),
            ],
        }
    )
    await send({"type": "http.response.body", "body": body})
