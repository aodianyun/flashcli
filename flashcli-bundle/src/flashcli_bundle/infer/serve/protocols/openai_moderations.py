"""OpenAI /v1/moderations host route."""

from __future__ import annotations

import logging
from typing import Any

from fastapi import FastAPI, HTTPException, Request

from flashcli_bundle.infer.engines.base import ModerationRequest, ModerationResult
from flashcli_bundle.infer.serve.inference import InferenceGate
from flashcli_bundle.infer.serve.protocols.common import call_engine, new_id, server_error

log = logging.getLogger(__name__)


def mount(app: FastAPI, engine: Any, gate: InferenceGate) -> None:
    @app.post("/v1/moderations")
    async def moderations(request: Request, body: dict[str, Any]):
        raw = body.get("input")
        if isinstance(raw, str):
            inputs = [raw]
        elif isinstance(raw, list) and all(isinstance(item, str) for item in raw):
            inputs = list(raw)
        else:
            raise HTTPException(400, "input must be a string or array of strings")
        if not inputs:
            raise HTTPException(400, "input must not be empty")
        method = getattr(engine, "moderate", None)
        if method is None:
            raise HTTPException(
                501,
                {"message": "the bundle does not expose moderation", "code": "not_implemented"},
            )
        req = ModerationRequest(
            input=inputs,
            model=str(body.get("model", "")),
            extras={k: v for k, v in body.items() if k not in {"input", "model"} and v is not None},
        )
        try:
            result = await call_engine(
                gate,
                engine,
                request.headers.get("x-request-id") or new_id("modr"),
                method,
                req,
            )
        except HTTPException:
            raise
        except Exception:
            log.exception("moderation failed")
            raise server_error() from None
        if not isinstance(result, ModerationResult):
            log.error("engine moderate() returned %s instead of ModerationResult", type(result))
            raise server_error()
        if len(result.results) != len(inputs):
            log.error(
                "engine returned %d moderation results for %d inputs",
                len(result.results),
                len(inputs),
            )
            raise server_error()
        return {
            "id": new_id("modr"),
            "model": req.model or engine.model_id,
            "results": result.results,
            "usage": result.usage,
        }
