"""OpenAI/Anthropic error-envelope contract for the host-owned serve layer.

These tests pin the behaviour documented in ``docs/bundle_serve_protocols.md``:
a single ``{"error": {message, type, param, code}}`` envelope on every OpenAI
route, ``429`` + ``Retry-After`` when the inference slot is busy, fixed ``500``
messages that never leak exception text, ``X-Request-ID`` on every response, and
the Anthropic shape for ``/v1/messages``.
"""

from __future__ import annotations

import pytest
from fastapi.testclient import TestClient

from flashcli_bundle.infer.serve.app import build_app
from flashcli_bundle.infer.serve.inference import GpuBusyError, InferenceGate
from flashcli_bundle.protocol import (
    AudioTranscriptionResult,
    ChatChunk,
    ChatResult,
    EmbeddingResult,
    ImageGenerationResult,
    ModerationResult,
    SpeechResult,
)

FIXED_500 = "The server had an error while processing your request. Sorry about that!"
SECRET = "boom-secret-token"

CAPS = [
    "openai.chat",
    "openai.completions",
    "openai.responses",
    "openai.embeddings",
    "openai.moderations",
    "openai.audio.transcriptions",
    "openai.audio.speech",
    "openai.images.generations",
    "openai.videos",
    "openai.audios",
    "openai.music",
    "anthropic.messages",
]


class StubEngine:
    model_id = "fake-model"

    def __init__(self, *, fail: str = "", speech_media_type: str = "audio/wav") -> None:
        self.fail = fail
        self.speech_media_type = speech_media_type

    def _maybe_fail(self, name: str) -> None:
        if self.fail == name:
            raise RuntimeError(SECRET)

    def load(self, checkpoint, preset) -> None:  # noqa: ANN001
        del checkpoint, preset

    def warmup(self, spec: str | None) -> None:
        del spec

    def chat(self, request):  # noqa: ANN001
        self._maybe_fail("chat")
        return ChatResult(content="hello", finish_reason="stop")

    def chat_stream(self, request):  # noqa: ANN001
        self._maybe_fail("chat")
        yield ChatChunk(content_delta="hello", finish_reason="stop")

    def embed(self, request):  # noqa: ANN001
        self._maybe_fail("embed")
        return EmbeddingResult(embeddings=[[0.1] for _ in request.input])

    def moderate(self, request):  # noqa: ANN001
        self._maybe_fail("moderate")
        return ModerationResult(
            results=[{"flagged": False, "categories": {}, "category_scores": {}}]
        )

    def transcribe(self, request):  # noqa: ANN001
        self._maybe_fail("transcribe")
        return AudioTranscriptionResult(text="hi")

    def speech(self, request):  # noqa: ANN001
        self._maybe_fail("speech")
        return SpeechResult(audio=b"RIFF", media_type=self.speech_media_type)

    def generate_images(self, request):  # noqa: ANN001
        self._maybe_fail("images")
        return ImageGenerationResult(
            images=[b"PNG"], response_format=request.response_format
        )

    def create_video(self, request):  # noqa: ANN001
        self._maybe_fail("video")
        return {"id": "video_1", "status": "queued"}

    def list_videos(self) -> list[dict]:
        return []

    def get_video(self, video_id: str) -> dict:
        raise KeyError(video_id)

    def download_video(self, video_id: str) -> bytes:
        raise KeyError(video_id)

    def delete_video(self, video_id: str) -> bool:
        return False

    def create_audio(self, request):  # noqa: ANN001
        self._maybe_fail("audio")
        return {"id": "audio_1", "status": "completed"}

    def create_music(self, request):  # noqa: ANN001
        self._maybe_fail("music")
        return {"id": "music_1", "status": "completed"}

    def list_audios(self) -> list[dict]:
        return []

    list_music = list_audios
    get_audio = get_music = get_video
    download_audio = download_music = download_video
    delete_audio = delete_music = delete_video


def make_client(engine=None, caps=None, **kwargs) -> TestClient:
    return TestClient(
        build_app(engine or StubEngine(), serve_capabilities=CAPS if caps is None else caps),
        **kwargs,
    )


def assert_envelope(response, status: int, *, code=None) -> dict:
    assert response.status_code == status, response.text
    body = response.json()
    assert set(body) == {"error"}
    error = body["error"]
    assert set(error) == {"message", "type", "param", "code"}
    assert error["type"] in {"invalid_request_error", "rate_limit_error", "server_error"}
    assert response.headers.get("x-request-id")
    if code is not None:
        assert error["code"] == code, error
    return error


# --------------------------------------------------------------------------- #
# Envelope shape, request id, malformed bodies
# --------------------------------------------------------------------------- #


def test_openai_error_envelope_shape_and_request_id() -> None:
    with make_client(caps=["openai.chat"]) as client:
        response = client.post("/v1/chat/completions", json={})
        error = assert_envelope(response, 400)
        assert error["type"] == "invalid_request_error"


def test_request_id_is_echoed_from_the_client() -> None:
    with make_client(caps=["openai.chat"]) as client:
        response = client.get("/health", headers={"x-request-id": "client-id-123"})
        assert response.status_code == 200
        assert response.headers["x-request-id"] == "client-id-123"


def test_malformed_json_returns_400_and_never_echoes_the_body() -> None:
    with make_client(caps=["openai.chat"]) as client:
        response = client.post(
            "/v1/chat/completions",
            content=b'{"messages": [oops-secret-token',
            headers={"content-type": "application/json"},
        )
        error = assert_envelope(response, 400)
        # OpenAI returns neither a code nor a param when the body cannot be parsed.
        assert error["code"] is None
        assert error["param"] is None
        assert "oops-secret-token" not in response.text
        assert "not valid JSON" in error["message"]


@pytest.mark.parametrize(
    "body", [b"", b"[]", b"null"], ids=["empty", "array", "null"]
)
def test_non_object_body_does_not_claim_invalid_json(body: bytes) -> None:
    with make_client(caps=["openai.audio.speech"]) as client:
        response = client.post(
            "/v1/audio/speech",
            content=body,
            headers={"content-type": "application/json"},
        )
        error = assert_envelope(response, 400)
        assert error["code"] is None
        assert error["param"] is None
        assert "not valid JSON" not in error["message"]


def test_unknown_route_uses_the_envelope() -> None:
    with make_client(caps=[]) as client:
        response = client.get("/v1/does-not-exist")
        assert_envelope(response, 404)


# --------------------------------------------------------------------------- #
# Busy slot -> 429 + Retry-After on every HTTP route
# --------------------------------------------------------------------------- #


def _patch_busy(monkeypatch: pytest.MonkeyPatch) -> None:
    async def busy(self, request_id, **kwargs):  # noqa: ANN001
        raise GpuBusyError("busy")

    monkeypatch.setattr(InferenceGate, "acquire", busy)


@pytest.mark.parametrize(
    ("path", "payload"),
    [
        ("/v1/chat/completions", {"messages": [{"role": "user", "content": "x"}]}),
        ("/v1/completions", {"prompt": "x"}),
        ("/v1/responses", {"input": "x"}),
        ("/v1/embeddings", {"input": "x"}),
        ("/v1/moderations", {"input": "x"}),
        ("/v1/audio/speech", {"input": "x"}),
        ("/v1/images/generations", {"prompt": "x"}),
        ("/v1/videos", {"prompt": "x"}),
        ("/v1/audios", {"prompt": "x"}),
        ("/v1/music", {"prompt": "x"}),
    ],
)
def test_busy_slot_returns_429_on_every_route(
    monkeypatch: pytest.MonkeyPatch, path: str, payload: dict
) -> None:
    _patch_busy(monkeypatch)
    with make_client() as client:
        response = client.post(path, json=payload)
        error = assert_envelope(response, 429, code="rate_limit_exceeded")
        assert error["type"] == "rate_limit_error"
        assert response.headers["retry-after"] == "5"


def test_busy_stream_emits_rate_limit_event(monkeypatch: pytest.MonkeyPatch) -> None:
    _patch_busy(monkeypatch)
    with make_client(caps=["openai.chat"]) as client:
        response = client.post(
            "/v1/chat/completions",
            json={"messages": [{"role": "user", "content": "x"}], "n": 2, "stream": True},
        )
        assert response.status_code == 200
        assert "rate_limit_exceeded" in response.text
        assert "server_busy" not in response.text
        assert "gpu_busy" not in response.text


def test_busy_anthropic_keeps_the_anthropic_shape(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _patch_busy(monkeypatch)
    with make_client(caps=["anthropic.messages"]) as client:
        response = client.post(
            "/v1/messages",
            json={"max_tokens": 8, "messages": [{"role": "user", "content": "x"}]},
        )
        assert response.status_code == 429
        body = response.json()
        assert body["type"] == "error"
        assert body["error"]["type"] == "rate_limit_error"
        assert response.headers["retry-after"] == "5"


# --------------------------------------------------------------------------- #
# Fixed 500 text: no exception text on any route
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize(
    ("path", "payload", "kwargs", "fail"),
    [
        ("/v1/chat/completions", {"messages": [{"role": "user", "content": "x"}]}, {}, "chat"),
        ("/v1/completions", {"prompt": "x"}, {}, "chat"),
        ("/v1/responses", {"input": "x"}, {}, "chat"),
        ("/v1/audio/speech", {"input": "x"}, {}, "speech"),
        ("/v1/images/generations", {"prompt": "x"}, {}, "images"),
        ("/v1/videos", {"prompt": "x"}, {}, "video"),
        ("/v1/audios", {"prompt": "x"}, {}, "audio"),
        ("/v1/music", {"prompt": "x"}, {}, "music"),
    ],
)
def test_500_never_leaks_exception_text(
    path: str, payload: dict, kwargs: dict, fail: str
) -> None:
    engine = StubEngine(fail=fail)
    with make_client(engine) as client:
        response = client.post(path, json=payload, **kwargs)
        error = assert_envelope(response, 500)
        assert error["message"] == FIXED_500
        assert SECRET not in response.text


def test_transcription_500_never_leaks_exception_text() -> None:
    engine = StubEngine(fail="transcribe")
    with make_client(engine, caps=["openai.audio.transcriptions"]) as client:
        response = client.post(
            "/v1/audio/transcriptions",
            files={"file": ("a.wav", b"RIFF", "audio/wav")},
            data={"model": "m"},
        )
        error = assert_envelope(response, 500)
        assert error["message"] == FIXED_500
        assert SECRET not in response.text


def test_unhandled_exception_is_an_envelope() -> None:
    class BoomRoute(StubEngine):
        def register_routes(self, app) -> None:  # noqa: ANN001
            @app.get("/v1/boom")
            async def boom():
                raise RuntimeError(SECRET)

    with make_client(BoomRoute(), caps=[], raise_server_exceptions=False) as client:
        response = client.get("/v1/boom")
        error = assert_envelope(response, 500)
        assert error["type"] == "server_error"
        assert error["message"] == FIXED_500
        assert SECRET not in response.text


# --------------------------------------------------------------------------- #
# 501 and audio media-type edge cases
# --------------------------------------------------------------------------- #


def test_missing_capability_method_returns_envelope_501() -> None:
    class NoSpeech(StubEngine):
        speech = None

    with make_client(NoSpeech(), caps=["openai.audio.speech"]) as client:
        response = client.post("/v1/audio/speech", json={"input": "x"})
        error = assert_envelope(response, 501, code="not_implemented")
        assert error["type"] == "server_error"


def test_speech_without_media_type_returns_envelope_500() -> None:
    engine = StubEngine(speech_media_type="")
    with make_client(engine, caps=["openai.audio.speech"]) as client:
        response = client.post(
            "/v1/audio/speech", json={"input": "x", "response_format": "webm"}
        )
        error = assert_envelope(response, 500)
        assert error["message"] == FIXED_500


# --------------------------------------------------------------------------- #
# Anthropic non-stream errors keep the Anthropic shape
# --------------------------------------------------------------------------- #


def test_anthropic_validation_errors_keep_the_anthropic_shape() -> None:
    with make_client(caps=["anthropic.messages"]) as client:
        response = client.post("/v1/messages", json={})
        assert response.status_code == 400
        body = response.json()
        assert body["type"] == "error"
        assert set(body["error"]) == {"type", "message"}
        assert body["error"]["type"] == "invalid_request_error"
