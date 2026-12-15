"""Unified OpenAI-compatible HTTP API for all ServeEngine implementations."""

from __future__ import annotations

import inspect
import json
import os
import time
import uuid
from contextlib import asynccontextmanager
from typing import Any

from fastapi import FastAPI, HTTPException, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse, StreamingResponse
from starlette.exceptions import HTTPException as StarletteHTTPException
from starlette.middleware.base import BaseHTTPMiddleware

from flashcli_bundle.capabilities import (
    ANTHROPIC_COUNT_TOKENS,
    ANTHROPIC_MESSAGES,
    ANTHROPIC_MODELS,
    OPENAI_AUDIO_SPEECH,
    OPENAI_AUDIO_TRANSCRIPTIONS,
    OPENAI_AUDIOS,
    OPENAI_AUDIO_TRANSLATIONS,
    OPENAI_EMBEDDINGS,
    OPENAI_IMAGES_EDITS,
    OPENAI_IMAGES_GENERATIONS,
    OPENAI_IMAGES_VARIATIONS,
    OPENAI_MODERATIONS,
    OPENAI_MUSIC,
    OPENAI_REALTIME,
    OPENAI_VIDEOS,
    LEGACY_SERVE_CAPABILITIES,
    OPENAI_CHAT,
    OPENAI_COMPLETIONS,
    OPENAI_RESPONSES,
)
from flashcli_bundle.infer.engines.base import ChatRequest, ServeEngine
from flashcli_bundle.infer.serve.gating import (
    GATED_STANDARD_METHODS,
    GatedRoutesMiddleware,
    InFlightMiddleware,
    collect_overridden_standard,
    gated_route_payload,
    parse_declared_routes,
    strip_host_owned_routes,
    validate_declared_routes,
)
from flashcli_bundle.infer.serve.inference import (
    GpuBusyError,
    GpuQueueFullError,
    InferenceGate,
    iter_on_inference_loop,
)
from flashcli_bundle.infer.serve.openai_bridge import (
    chat_result_to_completion_payload,
    parse_chat_completions_body,
)
from flashcli_bundle.infer.serve.protocols.anthropic import (
    mount_count_tokens,
    mount_messages,
)
from flashcli_bundle.infer.serve.protocols.common import (
    gpu_busy,
    gpu_busy_event,
    gpu_queue_full,
    gpu_queue_full_event,
    server_error,
    server_error_event,
)
from flashcli_bundle.infer.serve.protocols.openai_audio import (
    mount_speech,
    mount_transcriptions,
)
from flashcli_bundle.infer.serve.protocols.openai_audio_jobs import (
    mount_audios,
    mount_music,
)
from flashcli_bundle.infer.serve.protocols.openai_embeddings import (
    mount as mount_embeddings,
)
from flashcli_bundle.infer.serve.protocols.openai_images import (
    mount as mount_images,
)
from flashcli_bundle.infer.serve.protocols.openai_moderations import (
    mount as mount_moderations,
)
from flashcli_bundle.infer.serve.protocols.openai_realtime import (
    mount as mount_realtime,
)
from flashcli_bundle.infer.serve.protocols.openai_videos import (
    mount as mount_videos,
)
from flashcli_bundle.infer.serve.protocols.openai_completions import (
    mount as mount_openai_completions,
)
from flashcli_bundle.infer.serve.protocols.openai_responses import (
    mount as mount_openai_responses,
)
from flashcli_bundle.infer.serve.protocols.registry import mount_unimplemented
from flashcli_bundle.infer.serve.request_log import (
    RequestTimer,
    client_label,
    format_enable_thinking_resolved,
    header_hint,
    log,
    resolve_enable_thinking,
    summarize_chat_body,
    usage_summary,
)


def build_app(
    engine: ServeEngine,
    *,
    serve_capabilities: list[str] | None = None,
    serve_concurrency: int = 1,
) -> FastAPI:
    capabilities = set(
        LEGACY_SERVE_CAPABILITIES
        if serve_capabilities is None
        else serve_capabilities
    )
    try:
        concurrency = max(1, int(serve_concurrency))
    except (TypeError, ValueError):
        concurrency = 1
    gate = InferenceGate(limit=concurrency)
    gated_routes: set[tuple[str, str]] = set()

    @asynccontextmanager
    async def lifespan(_app: FastAPI):
        try:
            yield
        finally:
            try:
                drain = float(os.environ.get("FLASHCLI_SERVE_DRAIN_SEC", "10"))
            except ValueError:
                drain = 10.0
            await gate.shutdown(drain)

    app = FastAPI(title="flashcli unified serve", lifespan=lifespan)
    app.state.inference_gate = gate
    app.state.gated_routes = gated_routes

    def _error_type(status: int) -> str:
        if status == 429:
            return "rate_limit_error"
        if status >= 500:
            return "server_error"
        return "invalid_request_error"

    def _envelope(payload: Any, status: int) -> dict[str, Any]:
        """Normalise a raised ``detail`` into the OpenAI error object.

        ``type`` is always derived from the status code, so a bundle cannot
        introduce a value outside the documented three; only ``message``,
        ``param`` and ``code`` come from the raised detail.
        """
        if isinstance(payload, dict):
            inner = payload.get("error")
            if isinstance(inner, dict):
                payload = inner
            message = payload.get("message")
            param = payload.get("param")
            code = payload.get("code")
        else:
            message = payload
            param = None
            code = None
        if code is None and status == 413:
            code = "request_too_large"
        return {
            "message": str(message) if message not in (None, "") else "Request failed.",
            "type": _error_type(status),
            "param": None if param is None else str(param),
            "code": None if code is None else str(code),
        }

    def _request_id(request: Request) -> str | None:
        rid = getattr(request.state, "request_id", None)
        return rid or request.headers.get("x-request-id")

    def _error_headers(request: Request) -> dict[str, str]:
        headers: dict[str, str] = {}
        rid = _request_id(request)
        if rid:
            headers["x-request-id"] = rid
        return headers

    def _anthropic_error_type(status: int) -> str:
        return {
            400: "invalid_request_error",
            401: "authentication_error",
            403: "permission_error",
            404: "not_found_error",
            413: "request_too_large",
            429: "rate_limit_error",
            500: "api_error",
            503: "overloaded_error",
            504: "timeout_error",
            529: "overloaded_error",
        }.get(status, "api_error" if status >= 500 else "invalid_request_error")

    def _is_anthropic(request: Request) -> bool:
        return request.url.path.startswith("/v1/messages")

    @app.exception_handler(StarletteHTTPException)
    async def _http_error(request: Request, exc: StarletteHTTPException):
        headers = dict(getattr(exc, "headers", None) or {})
        headers.update(_error_headers(request))
        envelope = _envelope(exc.detail, exc.status_code)
        if _is_anthropic(request):
            return JSONResponse(
                status_code=exc.status_code,
                content={
                    "type": "error",
                    "error": {
                        "type": _anthropic_error_type(exc.status_code),
                        "message": envelope["message"],
                    },
                },
                headers=headers,
            )
        return JSONResponse(
            status_code=exc.status_code,
            content={"error": envelope},
            headers=headers,
        )

    @app.exception_handler(RequestValidationError)
    async def _validation_error(request: Request, exc: RequestValidationError):
        # Never echo the offending body: FastAPI's ``errors()`` includes the raw
        # ``input`` value, which may be user text or a file path.
        # A body that cannot be parsed carries neither a param nor a code: that is
        # what OpenAI returns, and an invented code makes gateways mis-branch.
        first = (exc.errors() or [{}])[0]
        malformed_json = first.get("type") == "json_invalid"
        loc = [
            str(part)
            for part in first.get("loc", ())
            if part not in ("body", "query", "path")
        ]
        return JSONResponse(
            status_code=400,
            headers=_error_headers(request),
            content={
                "error": {
                    "message": (
                        "The request body is not valid JSON for this endpoint."
                        if malformed_json
                        else "The request is not valid for this endpoint."
                    ),
                    "type": "invalid_request_error",
                    "param": None if malformed_json else (loc[-1] if loc else None),
                    "code": None,
                }
            },
        )

    @app.exception_handler(Exception)
    async def _unhandled_error(request: Request, exc: Exception):
        # Anything a route forgot to catch still leaves as the OpenAI envelope and
        # is still traceable through ``X-Request-ID`` plus the log line.
        log.exception(
            "unhandled error | id=%s | %s %s",
            _request_id(request),
            request.method,
            request.url.path,
        )
        return JSONResponse(
            status_code=500,
            headers=_error_headers(request),
            content={"error": server_error_event()["error"]},
        )

    def _add_gate_headers(response: Any, *, counted: bool) -> None:
        # Report the state the host will be in once this response finishes.
        # Exempt paths (/health, /v1/models*, drain/resume) were never counted,
        # so subtracting one would understate in-flight work.
        in_flight = max(0, gate.in_flight_requests - (1 if counted else 0))
        idle = in_flight == 0 and gate.active_tasks == 0 and gate.queue_depth == 0
        state = gate.state if gate.state == "draining" else ("idle" if idle else "busy")
        response.headers["x-flashcli-active-tasks"] = str(gate.active_tasks)
        response.headers["x-flashcli-queue-depth"] = str(gate.queue_depth)
        response.headers["x-flashcli-queue-max"] = str(gate.queue_max)
        response.headers["x-flashcli-in-flight"] = str(in_flight)
        response.headers["x-flashcli-idle"] = "1" if idle else "0"
        response.headers["x-flashcli-state"] = state

    class AccessLogMiddleware(BaseHTTPMiddleware):
        async def dispatch(self, request: Request, call_next):
            req_id = request.headers.get("x-request-id") or uuid.uuid4().hex[:12]
            request.state.request_id = req_id

            if request.url.path in ("/health", "/v1/models"):
                response = await call_next(request)
                response.headers["x-request-id"] = req_id
                _add_gate_headers(response, counted=False)
                return response

            timer = RequestTimer()
            request.state.timer = timer
            client = client_label(request)
            extra = header_hint(request)
            log.info(
                "→ %s %s | id=%s | from=%s | model=%s%s",
                request.method,
                request.url.path,
                req_id,
                client,
                engine.model_id,
                f" | {extra}" if extra else "",
            )
            try:
                response = await call_next(request)
                response.headers["x-request-id"] = req_id
                _add_gate_headers(
                    response,
                    counted=bool(
                        (request.scope.get("state") or {}).get("in_flight_counted")
                    ),
                )
                log.info(
                    "← %s %s | id=%s | from=%s | status=%s | %.1f ms",
                    request.method,
                    request.url.path,
                    req_id,
                    client,
                    response.status_code,
                    timer.elapsed_ms,
                )
                return response
            except HTTPException as exc:
                log.warning(
                    "← %s %s | id=%s | from=%s | status=%s | %.1f ms | %s",
                    request.method,
                    request.url.path,
                    req_id,
                    client,
                    exc.status_code,
                    timer.elapsed_ms,
                    exc.detail,
                )
                raise
            except Exception:
                log.exception(
                    "← %s %s | id=%s | from=%s | failed | %.1f ms",
                    request.method,
                    request.url.path,
                    req_id,
                    client,
                    timer.elapsed_ms,
                )
                raise

    app.add_middleware(GatedRoutesMiddleware, gate=gate, routes=gated_routes)
    app.add_middleware(AccessLogMiddleware)
    # Outermost: counts the whole request (including a stream) for /health.idle.
    app.add_middleware(InFlightMiddleware, gate=gate)

    before_routes = list(app.routes)
    declared_raw = None
    if hasattr(engine, "register_routes"):
        declared_raw = engine.register_routes(app)
    removed = strip_host_owned_routes(app, before_routes)
    for path in removed:
        log.warning("serve host ignored bundle route %s: the host owns this route", path)
    after_routes = list(app.routes)
    gated_routes.update(collect_overridden_standard(before_routes, after_routes))
    declared_routes = parse_declared_routes(declared_raw)
    validate_declared_routes(app, declared_routes)
    for route in declared_routes:
        if (route.method, route.path) in GATED_STANDARD_METHODS:
            if route.hold == "job":
                raise ValueError(
                    f"{route.method} {route.path} is a standard route; "
                    "register_routes cannot declare it as a job"
                )
            # A standard route is already classified by path; the override
            # above added it. Do not gate it twice.
            continue
        if route.hold != "request":
            # Job-scoped routes hold the slot in their worker, for the whole
            # job, not for the create request.
            continue
        gated_routes.add((route.method, route.path))

    def _effective_gated_routes() -> set[tuple[str, str]]:
        keys = set(gated_routes)
        for route in app.routes:
            path = getattr(route, "path", None)
            for method in getattr(route, "methods", None) or ():
                key = (str(method).upper(), str(path))
                if key in GATED_STANDARD_METHODS:
                    keys.add(key)
        return keys

    def _health_snapshot() -> dict[str, Any]:
        busy = gate.is_busy
        payload: dict[str, Any] = {
            "status": "ok",
            "model": engine.model_id,
            "state": gate.state,
            "idle": gate.idle,
            "inference_busy": busy,
            "active_tasks": gate.active_tasks,
            "in_flight_requests": gate.in_flight_requests,
            "queue_depth": gate.queue_depth,
            "queue_max": gate.queue_max,
            "gated_routes": gated_route_payload(_effective_gated_routes()),
        }
        if busy and gate.busy_holder:
            payload["inference_holder"] = gate.busy_holder
        return payload

    @app.get("/health")
    async def health():
        return _health_snapshot()

    @app.post("/__flashcli/drain")
    async def drain(wait: int = 0, timeout_ms: int = 5000):
        gate.begin_drain()
        if not wait:
            return {"status": "draining"}
        timeout = max(0.01, min(60.0, float(timeout_ms) / 1000.0))
        drained = await gate.wait_idle(timeout)
        payload = _health_snapshot()
        payload["drained"] = drained
        return payload

    @app.post("/__flashcli/resume")
    async def resume():
        gate.resume()
        return {"status": "ready"}

    @app.get("/v1/models")
    async def list_models(request: Request):
        if ANTHROPIC_MODELS in capabilities and request.headers.get("anthropic-version"):
            from datetime import datetime, timezone

            raw_limit = request.query_params.get("limit")
            try:
                limit = int(raw_limit) if raw_limit is not None else 20
            except ValueError:
                raise HTTPException(
                    400, "limit must be an integer between 1 and 1000"
                ) from None
            if limit < 1 or limit > 1000:
                raise HTTPException(400, "limit must be between 1 and 1000")

            cursor = request.query_params.get("after_id") or request.query_params.get(
                "before_id"
            )
            # A single-model host has no page after/before a cursor id.
            items = [] if cursor is not None else [engine.model_id]
            items = items[:limit]
            created = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
            data = [
                {
                    "type": "model",
                    "id": model_id,
                    "display_name": model_id,
                    "created_at": created,
                }
                for model_id in items
            ]
            return {
                "data": data,
                "has_more": False,
                "first_id": data[0]["id"] if data else None,
                "last_id": data[-1]["id"] if data else None,
            }
        return {
            "object": "list",
            "data": [
                {
                    "id": engine.model_id,
                    "object": "model",
                    "created": int(time.time()),
                    "owned_by": "flashcli",
                }
            ],
        }

    @app.get("/v1/models/{model_id}")
    async def retrieve_model(model_id: str, request: Request):
        anthropic = (
            ANTHROPIC_MODELS in capabilities
            and bool(request.headers.get("anthropic-version"))
        )
        if model_id != engine.model_id:
            if anthropic:
                return JSONResponse(
                    status_code=404,
                    content={
                        "type": "error",
                        "error": {
                            "type": "not_found_error",
                            "message": f"model {model_id!r} not found",
                        },
                    },
                )
            return JSONResponse(
                status_code=404,
                content={
                    "error": {
                        "message": f"The model '{model_id}' does not exist",
                        "type": "invalid_request_error",
                        "param": None,
                        "code": "model_not_found",
                    }
                },
            )
        if anthropic:
            from datetime import datetime, timezone

            created = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
            return {
                "type": "model",
                "id": engine.model_id,
                "display_name": engine.model_id,
                "created_at": created,
            }
        return {
            "id": engine.model_id,
            "object": "model",
            "created": int(time.time()),
            "owned_by": "flashcli",
        }

    def _parse_chat_request(body: dict[str, Any]) -> ChatRequest:
        try:
            return parse_chat_completions_body(body)
        except ValueError as exc:
            raise HTTPException(400, str(exc)) from exc

    async def _chat_result(req: ChatRequest) -> Any:
        if hasattr(engine, "chat_async"):
            return await engine.chat_async(req)
        result = engine.chat(req)
        if inspect.isawaitable(result):
            result = await result
        return result

    async def _chunk_iter(req: ChatRequest):
        if hasattr(engine, "chat_stream_async"):
            async for chunk in engine.chat_stream_async(req):
                yield chunk
            return

        async def _sync_bridge():
            for chunk in engine.chat_stream(req):
                yield chunk

        async for chunk in _sync_bridge():
            yield chunk

    async def chat_completions(request: Request, body: dict[str, Any]):
        req_id = getattr(request.state, "request_id", None) or uuid.uuid4().hex[:12]
        timer: RequestTimer = getattr(request.state, "timer", None) or RequestTimer()
        client = client_label(request)
        thinking_value, thinking_source = resolve_enable_thinking(body)
        thinking_line = format_enable_thinking_resolved(
            thinking_value, thinking_source
        )
        # Hoist enable_thinking for FlashRT in the bundle (chat_request_to_openai_body).
        summary = summarize_chat_body(body, thinking_log=thinking_line)

        log.info(
            "chat START | id=%s | from=%s | model=%s | %s",
            req_id,
            client,
            engine.model_id,
            summary,
        )

        try:
            req = _parse_chat_request(body)
        except HTTPException:
            log.warning(
                "chat END | id=%s | from=%s | status=400 | %.1f ms | invalid body",
                req_id,
                client,
                timer.elapsed_ms,
            )
            raise

        raw_n = body.get("n")
        try:
            n = int(raw_n) if raw_n is not None else 1
        except (TypeError, ValueError):
            raise HTTPException(400, "n must be an integer") from None
        if n < 1:
            raise HTTPException(400, "n must be >= 1")

        completion_id = f"chatcmpl-{uuid.uuid4().hex[:24]}"
        created = int(time.time())

        if not req.stream:
            try:
                results = [
                    await gate.run(req_id, _chat_result(req)) for _ in range(n)
                ]
            except GpuQueueFullError:
                log.warning(
                    "chat END | id=%s | from=%s | status=429 queue_full | %.1f ms | %s",
                    req_id,
                    client,
                    timer.elapsed_ms,
                    summary,
                )
                raise gpu_queue_full() from None
            except GpuBusyError:
                log.warning(
                    "chat END | id=%s | from=%s | status=429 rate_limit_exceeded | %.1f ms | %s",
                    req_id,
                    client,
                    timer.elapsed_ms,
                    summary,
                )
                raise gpu_busy(engine.model_id) from None
            except ValueError as exc:
                log.warning(
                    "chat END | id=%s | from=%s | status=400 | %.1f ms | %s",
                    req_id,
                    client,
                    timer.elapsed_ms,
                    exc,
                )
                raise HTTPException(400, str(exc)) from exc
            except Exception as exc:
                log.exception(
                    "chat END | id=%s | from=%s | status=500 | %.1f ms",
                    req_id,
                    client,
                    timer.elapsed_ms,
                )
                raise server_error() from exc

            result = results[0]
            usage_line = usage_summary(result.usage)
            log.info(
                "chat END | id=%s | from=%s | status=200 | %.1f ms | "
                "finish=%s | %s | %s%s",
                req_id,
                client,
                timer.elapsed_ms,
                result.finish_reason,
                thinking_line,
                usage_line,
                f" | {summary}" if not usage_line else "",
            )
            payload = chat_result_to_completion_payload(
                result,
                completion_id=completion_id,
                model_id=engine.model_id,
                created=created,
            )
            if n == 1:
                return payload

            choices: list[dict[str, Any]] = []
            usage: dict[str, Any] = {}
            for index, item in enumerate(results):
                choice = chat_result_to_completion_payload(
                    item,
                    completion_id=completion_id,
                    model_id=engine.model_id,
                    created=created,
                )["choices"][0]
                choice["index"] = index
                choices.append(choice)
                for key, value in (item.usage or {}).items():
                    if isinstance(value, (int, float)):
                        usage[key] = usage.get(key, 0) + value
            payload["choices"] = choices
            payload["usage"] = usage
            return payload

        if n > 1:
            async def stream_choices():
                for index in range(n):
                    try:
                        await gate.acquire(req_id)
                    except GpuQueueFullError:
                        yield f"data: {json.dumps(gpu_queue_full_event())}\n\n"
                        yield "data: [DONE]\n\n"
                        return
                    except GpuBusyError:
                        yield f"data: {json.dumps(gpu_busy_event())}\n\n"
                        yield "data: [DONE]\n\n"
                        return
                    try:
                        first_delta: dict[str, Any] = {"role": "assistant"}
                        if thinking_value:
                            first_delta["reasoning_content"] = ""
                            first_delta["reasoning"] = ""
                        else:
                            first_delta["content"] = ""
                        yield (
                            "data: "
                            + json.dumps(
                                {
                                    "id": completion_id,
                                    "object": "chat.completion.chunk",
                                    "created": created,
                                    "model": engine.model_id,
                                    "choices": [
                                        {
                                            "index": index,
                                            "delta": first_delta,
                                            "finish_reason": None,
                                        }
                                    ],
                                }
                            )
                            + "\n\n"
                        )
                        async for chunk in iter_on_inference_loop(
                            lambda: _chunk_iter(req),
                        ):
                            if chunk.reasoning_delta:
                                yield (
                                    "data: "
                                    + json.dumps(
                                        {
                                            "id": completion_id,
                                            "object": "chat.completion.chunk",
                                            "created": created,
                                            "model": engine.model_id,
                                            "choices": [
                                                {
                                                    "index": index,
                                                    "delta": {
                                                        "reasoning_content": chunk.reasoning_delta,
                                                        "reasoning": chunk.reasoning_delta,
                                                    },
                                                    "finish_reason": None,
                                                }
                                            ],
                                        }
                                    )
                                    + "\n\n"
                                )
                            if chunk.content_delta:
                                yield (
                                    "data: "
                                    + json.dumps(
                                        {
                                            "id": completion_id,
                                            "object": "chat.completion.chunk",
                                            "created": created,
                                            "model": engine.model_id,
                                            "choices": [
                                                {
                                                    "index": index,
                                                    "delta": {"content": chunk.content_delta},
                                                    "finish_reason": None,
                                                }
                                            ],
                                        }
                                    )
                                    + "\n\n"
                                )
                            for tc in chunk.tool_calls:
                                yield (
                                    "data: "
                                    + json.dumps(
                                        {
                                            "id": completion_id,
                                            "object": "chat.completion.chunk",
                                            "created": created,
                                            "model": engine.model_id,
                                            "choices": [
                                                {
                                                    "index": index,
                                                    "delta": {"tool_calls": [tc]},
                                                    "finish_reason": None,
                                                }
                                            ],
                                        }
                                    )
                                    + "\n\n"
                                )
                            if chunk.finish_reason:
                                last: dict[str, Any] = {
                                    "id": completion_id,
                                    "object": "chat.completion.chunk",
                                    "created": created,
                                    "model": engine.model_id,
                                    "choices": [
                                        {
                                            "index": index,
                                            "delta": {},
                                            "finish_reason": chunk.finish_reason,
                                        }
                                    ],
                                }
                                if chunk.usage:
                                    last["usage"] = dict(chunk.usage)
                                yield f"data: {json.dumps(last)}\n\n"
                                break
                    except Exception:
                        log.exception(
                            "chat stream error | id=%s | from=%s", req_id, client
                        )
                        yield f"data: {json.dumps(server_error_event())}\n\n"
                    finally:
                        gate.release(req_id)
                yield "data: [DONE]\n\n"

            return StreamingResponse(
                stream_choices(),
                media_type="text/event-stream",
                headers={
                    "Cache-Control": "no-cache",
                    "Connection": "keep-alive",
                    "X-Accel-Buffering": "no",
                },
            )

        try:
            await gate.acquire(req_id)
        except GpuQueueFullError:
            log.warning(
                "chat END | id=%s | from=%s | status=429 queue_full | %.1f ms | %s",
                req_id,
                client,
                timer.elapsed_ms,
                summary,
            )
            raise gpu_queue_full() from None
        except GpuBusyError:
            log.warning(
                "chat END | id=%s | from=%s | status=429 rate_limit_exceeded | %.1f ms | %s",
                req_id,
                client,
                timer.elapsed_ms,
                summary,
            )
            raise gpu_busy(engine.model_id) from None

        async def stream_chunks():
            end_logged = False
            finish_label: str | None = None
            usage_line = ""

            def _log_chat_end(status: str, *, use_warning: bool = False) -> None:
                nonlocal end_logged
                if end_logged:
                    return
                end_logged = True
                parts = [
                    f"chat END | id={req_id}",
                    f"from={client}",
                    f"status={status}",
                    f"{timer.elapsed_ms:.1f} ms",
                ]
                if finish_label:
                    parts.append(f"finish={finish_label}")
                if usage_line:
                    parts.append(usage_line)
                parts.append(thinking_line)
                msg = " | ".join(parts)
                if use_warning:
                    log.warning(msg)
                else:
                    log.info(msg)

            try:
                # Thinking: no empty ``content`` (avoids merging into the answer
                # bubble) but do open the reasoning channel immediately so clients
                # like OpenCode do not sit on "waiting for thinking" until TTFT.
                first_delta: dict[str, Any] = {"role": "assistant"}
                if thinking_value:
                    first_delta["reasoning_content"] = ""
                    first_delta["reasoning"] = ""
                else:
                    first_delta["content"] = ""
                first = {
                    "id": completion_id,
                    "object": "chat.completion.chunk",
                    "created": created,
                    "model": engine.model_id,
                    "choices": [
                        {
                            "index": 0,
                            "delta": first_delta,
                            "finish_reason": None,
                        }
                    ],
                }
                yield f"data: {json.dumps(first)}\n\n"

                async for chunk in iter_on_inference_loop(
                    lambda: _chunk_iter(req),
                ):
                    if chunk.reasoning_delta:
                        out = {
                            "id": completion_id,
                            "object": "chat.completion.chunk",
                            "created": created,
                            "model": engine.model_id,
                            "choices": [
                                {
                                    "index": 0,
                                    "delta": {
                                        "reasoning_content": (
                                            chunk.reasoning_delta
                                        ),
                                        # vLLM / some clients use ``reasoning``.
                                        "reasoning": chunk.reasoning_delta,
                                    },
                                    "finish_reason": None,
                                }
                            ],
                        }
                        yield f"data: {json.dumps(out)}\n\n"
                    if chunk.content_delta:
                        out = {
                            "id": completion_id,
                            "object": "chat.completion.chunk",
                            "created": created,
                            "model": engine.model_id,
                            "choices": [
                                {
                                    "index": 0,
                                    "delta": {"content": chunk.content_delta},
                                    "finish_reason": None,
                                }
                            ],
                        }
                        yield f"data: {json.dumps(out)}\n\n"
                    for tc in chunk.tool_calls:
                        out = {
                            "id": completion_id,
                            "object": "chat.completion.chunk",
                            "created": created,
                            "model": engine.model_id,
                            "choices": [
                                {
                                    "index": 0,
                                    "delta": {"tool_calls": [tc]},
                                    "finish_reason": None,
                                }
                            ],
                        }
                        yield f"data: {json.dumps(out)}\n\n"
                    if chunk.finish_reason:
                        finish_label = chunk.finish_reason
                        usage_line = usage_summary(chunk.usage)
                        last = {
                            "id": completion_id,
                            "object": "chat.completion.chunk",
                            "created": created,
                            "model": engine.model_id,
                            "choices": [
                                {
                                    "index": 0,
                                    "delta": {},
                                    "finish_reason": chunk.finish_reason,
                                }
                            ],
                        }
                        if chunk.usage:
                            usage_out = dict(chunk.usage)
                            last["usage"] = usage_out
                            flashrt_block = {
                                k: usage_out[k]
                                for k in (
                                    "prefill_ms",
                                    "decode_ms",
                                    "ttft_ms",
                                    "first_delta_ms",
                                    "decode_tok_per_s",
                                    "tok_per_s",
                                    "route",
                                )
                                if usage_out.get(k) is not None
                            }
                            if flashrt_block:
                                last["flashrt"] = flashrt_block
                        yield f"data: {json.dumps(last)}\n\n"
                        yield "data: [DONE]\n\n"
                        _log_chat_end("200 stream")
                        return
                _log_chat_end(
                    "200 stream no_finish_chunk",
                    use_warning=True,
                )
            except ValueError as exc:
                _log_chat_end(f"400 stream | {exc}", use_warning=True)
                err = {
                    "error": {
                        "message": str(exc),
                        "type": "invalid_request_error",
                        "code": "invalid_request",
                    }
                }
                yield f"data: {json.dumps(err)}\n\n"
                yield "data: [DONE]\n\n"
            except Exception as exc:
                _log_chat_end(f"500 stream | {exc}", use_warning=True)
                log.exception(
                    "chat stream error | id=%s | from=%s | %.1f ms",
                    req_id,
                    client,
                    timer.elapsed_ms,
                )
                err = server_error_event()
                yield f"data: {json.dumps(err)}\n\n"
                yield "data: [DONE]\n\n"
            finally:
                if not end_logged:
                    _log_chat_end(
                        "stream closed before finish (client disconnect or "
                        "proxy timeout); releasing GPU slot after stream cleanup",
                        use_warning=True,
                    )
                gate.release(req_id)

        return StreamingResponse(
            stream_chunks(),
            media_type="text/event-stream",
            headers={
                "Cache-Control": "no-cache",
                "Connection": "keep-alive",
                "X-Accel-Buffering": "no",
            },
        )

    if OPENAI_CHAT in capabilities:
        app.add_api_route("/v1/chat/completions", chat_completions, methods=["POST"])
    if OPENAI_COMPLETIONS in capabilities:
        mount_openai_completions(app, engine, gate)
    if OPENAI_RESPONSES in capabilities:
        mount_openai_responses(app, engine, gate)
    if ANTHROPIC_MESSAGES in capabilities:
        mount_messages(app, engine, gate)
    if ANTHROPIC_COUNT_TOKENS in capabilities:
        mount_count_tokens(app, engine)
    if OPENAI_EMBEDDINGS in capabilities:
        mount_embeddings(app, engine, gate)
    if OPENAI_AUDIO_TRANSCRIPTIONS in capabilities or OPENAI_AUDIO_TRANSLATIONS in capabilities:
        mount_transcriptions(app, engine, gate, capabilities)
    if OPENAI_AUDIO_SPEECH in capabilities:
        mount_speech(app, engine, gate)
    if (
        OPENAI_IMAGES_GENERATIONS in capabilities
        or OPENAI_IMAGES_EDITS in capabilities
        or OPENAI_IMAGES_VARIATIONS in capabilities
    ):
        mount_images(app, engine, gate, capabilities)
    if OPENAI_MODERATIONS in capabilities:
        mount_moderations(app, engine, gate)
    if OPENAI_VIDEOS in capabilities:
        mount_videos(app, engine, gate)
    if OPENAI_AUDIOS in capabilities:
        mount_audios(app, engine, gate)
    if OPENAI_MUSIC in capabilities:
        mount_music(app, engine, gate)
    if OPENAI_REALTIME in capabilities:
        mount_realtime(app, engine, gate)
    mount_unimplemented(app, capabilities)

    return app
