"""OpenAI-style asynchronous audio and music generation job host routes.

``openai.audios`` (text-to-audio, not speech) and ``openai.music``
(text-to-music) use the same job shape as ``openai.videos``:

    POST   <collection>                  create (gated)
    GET    <collection>                  list
    GET    <collection>/{id}             retrieve
    DELETE <collection>/{id}             delete
    GET    <collection>/{id}/content     download

Only the create call holds an inference slot. The engine returns job dicts;
``download_*`` returns :class:`AudioContent` so the bundle owns the media type.
"""

from __future__ import annotations

import logging
import time
from dataclasses import dataclass
from typing import Any, Callable

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import Response

from flashcli_bundle.infer.engines.base import AudioContent, AudioRequest, MusicRequest
from flashcli_bundle.infer.serve.inference import InferenceGate
from flashcli_bundle.infer.serve.protocols.common import call_engine, new_id, server_error

log = logging.getLogger(__name__)

_TRUE = {"true", "1", "yes", "on"}
_FALSE = {"false", "0", "no", "off"}


@dataclass(frozen=True)
class _JobAPI:
    path: str
    object: str  # job "object" value; delete returns "<object>.deleted"
    noun: str  # used in error messages
    id_prefix: str  # request-id prefix for logs
    create: str
    list: str
    get: str
    download: str
    delete: str
    build: Callable[[dict[str, Any], bytes | None], Any]


def _not_implemented(message: str) -> HTTPException:
    return HTTPException(501, {"message": message, "code": "not_implemented"})


def _optional_str(value: Any, key: str) -> str | None:
    """Optional string field: absent/null/empty -> None; any other type -> 400."""
    if value is None or value == "":
        return None
    if not isinstance(value, str):
        raise HTTPException(400, f"{key} must be a string")
    return value


def _text(fields: dict[str, Any], key: str) -> str:
    """Opaque text field: absent/null -> ""; any other non-string -> 400.

    Coercing numbers would hide client mistakes and is not part of the
    documented request shape, so only a JSON string (or null) is accepted.
    """
    value = fields.get(key)
    if value is None:
        return ""
    if not isinstance(value, str):
        raise HTTPException(400, f"{key} must be a string")
    return value


def _optional_seconds(value: Any) -> float | None:
    if value is None or value == "":
        return None
    if isinstance(value, bool):
        raise HTTPException(400, "seconds must be a number")
    try:
        seconds = float(value)
    except (TypeError, ValueError):
        raise HTTPException(400, "seconds must be a number") from None
    if not seconds > 0:
        raise HTTPException(400, "seconds must be greater than 0")
    return seconds


def _optional_bool(value: Any, key: str) -> bool | None:
    if value is None or value == "":
        return None
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        lowered = value.strip().lower()
        if lowered in _TRUE:
            return True
        if lowered in _FALSE:
            return False
    raise HTTPException(400, f"{key} must be a boolean")


_AUDIO_FIELDS = {"prompt", "model", "seconds", "response_format"}
_MUSIC_FIELDS = _AUDIO_FIELDS | {"lyrics", "instrumental"}


def _extras(fields: dict[str, Any], known: set[str]) -> dict[str, Any]:
    return {k: v for k, v in fields.items() if k not in known and v is not None}


def _audio_request(fields: dict[str, Any], reference: bytes | None) -> AudioRequest:
    return AudioRequest(
        prompt=_text(fields, "prompt"),
        model=_text(fields, "model"),
        seconds=_optional_seconds(fields.get("seconds")),
        response_format=_optional_str(fields.get("response_format"), "response_format"),
        input_reference=reference,
        extras=_extras(fields, _AUDIO_FIELDS),
    )


def _music_request(fields: dict[str, Any], reference: bytes | None) -> MusicRequest:
    return MusicRequest(
        prompt=_text(fields, "prompt"),
        model=_text(fields, "model"),
        lyrics=_optional_str(fields.get("lyrics"), "lyrics"),
        instrumental=_optional_bool(fields.get("instrumental"), "instrumental"),
        seconds=_optional_seconds(fields.get("seconds")),
        response_format=_optional_str(fields.get("response_format"), "response_format"),
        input_reference=reference,
        extras=_extras(fields, _MUSIC_FIELDS),
    )


AUDIOS = _JobAPI(
    path="/v1/audios",
    object="audio",
    noun="audio",
    id_prefix="audio",
    create="create_audio",
    list="list_audios",
    get="get_audio",
    download="download_audio",
    delete="delete_audio",
    build=_audio_request,
)

MUSIC = _JobAPI(
    path="/v1/music",
    object="music",
    noun="music",
    id_prefix="music",
    create="create_music",
    list="list_music",
    get="get_music",
    download="download_music",
    delete="delete_music",
    build=_music_request,
)


def _as_dict(job: Any) -> dict[str, Any]:
    if isinstance(job, dict):
        return dict(job)
    return dict(getattr(job, "__dict__", None) or {})


async def _maybe_await(value: Any) -> Any:
    if hasattr(value, "__await__"):
        return await value
    return value


def _mount(app: FastAPI, engine: Any, gate: InferenceGate, api: _JobAPI) -> None:
    def coerce(job: Any) -> dict[str, Any]:
        payload = _as_dict(job)
        payload.setdefault("object", api.object)
        payload.setdefault("status", "queued")
        payload.setdefault("created_at", int(time.time()))
        return payload

    def method(name: str) -> Any:
        fn = getattr(engine, name, None)
        if fn is None:
            raise _not_implemented(f"the bundle does not expose {api.noun} generation")
        return fn

    async def create(request: Request):
        content_type = request.headers.get("content-type", "")
        reference: bytes | None = None
        # Only JSON and multipart/form-data are public shapes; flashserver's
        # gateway resolves the model from exactly those, so urlencoded bodies
        # would behave differently through the two frontends.
        if content_type.startswith("multipart/form-data"):
            form = await request.form()
            upload = form.get("input_reference")
            if hasattr(upload, "read"):
                reference = await upload.read()
            fields: dict[str, Any] = {
                str(k): str(v) for k, v in form.items() if not hasattr(v, "read")
            }
        else:
            try:
                body = await request.json()
            except ValueError:  # JSONDecodeError and UnicodeDecodeError
                raise HTTPException(
                    400,
                    {
                        "message": "The request body is not valid JSON for this endpoint.",
                        "param": None,
                        "code": None,
                    },
                ) from None
            if not isinstance(body, dict):
                raise HTTPException(400, "request body must be a JSON object")
            fields = body
        req = api.build(fields, reference)
        fn = method(api.create)
        request_id = request.headers.get("x-request-id") or new_id(api.id_prefix)
        try:
            job = await call_engine(gate, engine, request_id, fn, req)
        except HTTPException:
            raise
        except Exception:
            log.exception("%s creation failed (id=%s)", api.noun, request_id)
            raise server_error() from None
        payload = _as_dict(job)
        if "id" not in payload:
            log.error("engine %s() returned a job without id", api.create)
            raise server_error()
        return coerce(payload)

    async def list_jobs(request: Request):
        fn = method(api.list)
        raw_limit = request.query_params.get("limit")
        try:
            limit = int(raw_limit) if raw_limit is not None else 20
        except ValueError:
            raise HTTPException(400, "limit must be an integer") from None
        if limit < 1 or limit > 100:
            raise HTTPException(400, "limit must be between 1 and 100")
        try:
            jobs = await _maybe_await(fn())
        except Exception:
            log.exception("%s list failed", api.noun)
            raise server_error() from None
        if not isinstance(jobs, (list, tuple)):
            log.error("engine %s() returned %s instead of a list", api.list, type(jobs))
            raise server_error()
        data = [coerce(job) for job in jobs]
        return {"object": "list", "data": data[:limit], "has_more": len(data) > limit}

    async def get_job(job_id: str):
        fn = method(api.get)
        try:
            job = await _maybe_await(fn(job_id))
        except KeyError:
            raise HTTPException(404, f"{api.noun} {job_id!r} not found") from None
        except Exception:
            log.exception("%s lookup failed", api.noun)
            raise server_error() from None
        if job is None:
            raise HTTPException(404, f"{api.noun} {job_id!r} not found")
        payload = _as_dict(job)
        payload.setdefault("object", api.object)
        return payload

    async def job_content(job_id: str):
        fn = method(api.download)
        try:
            content = await _maybe_await(fn(job_id))
        except KeyError:
            raise HTTPException(404, f"{api.noun} {job_id!r} not found") from None
        except Exception:
            log.exception("%s download failed", api.noun)
            raise server_error() from None
        if isinstance(content, AudioContent):
            if not content.media_type:
                log.error("engine %s() returned AudioContent without media_type", api.download)
                raise server_error()
            return Response(content=content.data, media_type=content.media_type)
        if isinstance(content, (bytes, bytearray)):
            return Response(content=bytes(content), media_type="application/octet-stream")
        log.error("engine %s() returned %s instead of AudioContent", api.download, type(content))
        raise server_error()

    async def delete_job(job_id: str):
        fn = method(api.delete)
        try:
            deleted = await _maybe_await(fn(job_id))
        except KeyError:
            raise HTTPException(404, f"{api.noun} {job_id!r} not found") from None
        except Exception:
            log.exception("%s delete failed", api.noun)
            raise server_error() from None
        return {"id": job_id, "object": f"{api.object}.deleted", "deleted": bool(deleted)}

    app.add_api_route(api.path, create, methods=["POST"])
    app.add_api_route(api.path, list_jobs, methods=["GET"])
    app.add_api_route(api.path + "/{job_id}", get_job, methods=["GET"])
    app.add_api_route(api.path + "/{job_id}", delete_job, methods=["DELETE"])
    app.add_api_route(api.path + "/{job_id}/content", job_content, methods=["GET"])


def mount_audios(app: FastAPI, engine: Any, gate: InferenceGate) -> None:
    _mount(app, engine, gate, AUDIOS)


def mount_music(app: FastAPI, engine: Any, gate: InferenceGate) -> None:
    _mount(app, engine, gate, MUSIC)
