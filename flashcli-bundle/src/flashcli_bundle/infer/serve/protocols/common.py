"""Shared helpers for host-owned protocol routes."""

from __future__ import annotations

import inspect
import json
import time
import uuid
from collections.abc import AsyncIterator
from typing import Any

from fastapi import HTTPException

from flashcli_bundle.infer.engines.base import ChatChunk, ChatRequest, ChatResult
from flashcli_bundle.infer.serve.inference import (
    QUEUE_FULL_MESSAGE,
    GpuBusyError,
    GpuQueueFullError,
    InferenceGate,
    iter_on_inference_loop,
)


def new_id(prefix: str) -> str:
    return f"{prefix}-{uuid.uuid4().hex[:24]}"


def now() -> int:
    return int(time.time())


def sse(data: Any) -> str:
    return f"data: {json.dumps(data, ensure_ascii=False)}\n\n"


BUSY_MESSAGE = "The engine is busy with another request; retry after it finishes."
SERVER_ERROR_MESSAGE = (
    "The server had an error while processing your request. Sorry about that!"
)


def gpu_busy(model_id: str) -> HTTPException:
    """Concurrency slot occupied.

    ``429 rate_limit_error`` rather than ``503``: openai-python maps ``503`` to the same
    ``InternalServerError`` as ``500``, so a client could not tell "busy, retry" from
    "broken, escalate". ``429`` is catchable as ``RateLimitError``.

    Note OpenAI's own *overload* signal is ``503 service_unavailable_error`` /
    ``server_is_overloaded``; this host deliberately uses ``429`` so SDK users can act
    on it. The deviation is documented in ``docs/bundle_serve_protocols.md``.
    """
    return HTTPException(
        status_code=429,
        detail={
            "message": BUSY_MESSAGE,
            "code": "rate_limit_exceeded",
            "param": None,
        },
        headers={"Retry-After": "5"},
    )


def gpu_busy_event() -> dict[str, Any]:
    """SSE payload for a busy slot (a stream has already returned ``200``)."""
    return {
        "error": {
            "message": BUSY_MESSAGE,
            "type": "rate_limit_error",
            "param": None,
            "code": "rate_limit_exceeded",
        }
    }


def gpu_queue_full() -> HTTPException:
    """Bounded inference queue exhausted (before the request was accepted)."""
    return HTTPException(
        status_code=429,
        detail={
            "message": QUEUE_FULL_MESSAGE,
            "code": "queue_full",
            "param": None,
        },
        headers={"Retry-After": "5"},
    )


def gpu_queue_full_event() -> dict[str, Any]:
    """SSE/background payload for a full inference queue."""
    return {
        "error": {
            "message": QUEUE_FULL_MESSAGE,
            "type": "rate_limit_error",
            "param": None,
            "code": "queue_full",
        }
    }


def server_error(code: str = "server_error") -> HTTPException:
    """Fixed-text ``500`` so internal exception text never reaches the client."""
    return HTTPException(
        status_code=500,
        detail={"message": SERVER_ERROR_MESSAGE, "code": code, "param": None},
    )


def server_error_event() -> dict[str, Any]:
    """SSE payload for an inference failure."""
    return {
        "error": {
            "message": SERVER_ERROR_MESSAGE,
            "type": "server_error",
            "param": None,
            "code": "server_error",
        }
    }


async def chat_once(gate: InferenceGate, engine: Any, request_id: str, req: ChatRequest) -> ChatResult:
    try:
        return await gate.run(request_id, chat_once_ungated(engine, req))
    except GpuQueueFullError:
        raise gpu_queue_full() from None
    except GpuBusyError:
        raise gpu_busy(engine.model_id) from None


async def chat_once_ungated(engine: Any, req: ChatRequest) -> ChatResult:
    """Run one chat call on the inference loop without acquiring the gate.

    Used by background jobs: the caller already holds a slot through
    ``InferenceGate.submit_background`` for the whole job.
    """
    if hasattr(engine, "chat_async"):
        return await engine.chat_async(req)
    result = engine.chat(req)
    if inspect.isawaitable(result):
        result = await result
    return result


async def call_engine(
    gate: InferenceGate,
    engine: Any,
    request_id: str,
    method: Any,
    *args: Any,
    **kwargs: Any,
) -> Any:
    """Run one engine method on the inference loop behind the shared gate.

    Sync engine methods run on the dedicated inference-loop thread; async
    methods are awaited there. The gate size comes from ``serve.concurrency``,
    so multiple requests can overlap when the bundle declares it and implements
    async (or otherwise thread-safe) methods.
    """

    async def _call() -> Any:
        result = method(*args, **kwargs)
        if inspect.isawaitable(result):
            result = await result
        return result

    try:
        return await gate.run(request_id, _call())
    except GpuQueueFullError:
        raise gpu_queue_full() from None
    except GpuBusyError:
        raise gpu_busy(engine.model_id) from None


async def chat_chunks(engine: Any, req: ChatRequest) -> AsyncIterator[ChatChunk]:
    async def _iter():
        if hasattr(engine, "chat_stream_async"):
            async for chunk in engine.chat_stream_async(req):
                yield chunk
            return
        for chunk in engine.chat_stream(req):
            yield chunk

    async for chunk in iter_on_inference_loop(lambda: _iter()):
        yield chunk
