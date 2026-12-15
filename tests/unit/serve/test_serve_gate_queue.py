"""Inference gate queue semantics and gated-route classification."""

from __future__ import annotations

import asyncio
import threading
import time
from pathlib import Path

import httpx
import pytest

import fastapi  # noqa: F401
from fastapi import Request, WebSocket
from starlette.websockets import WebSocketDisconnect

from flashcli_bundle.infer.serve.app import build_app
from flashcli_bundle.infer.serve.inference import (
    GpuBusyError,
    GpuQueueFullError,
    InferenceGate,
    default_busy_timeout_sec,
    default_queue_max,
)
from flashcli_bundle.protocol import ChatChunk, ChatResult


class _BaseEngine:
    model_id = "m"

    def load(self, checkpoint: Path, preset) -> None:  # noqa: ANN001
        del checkpoint, preset

    def warmup(self, spec: str | None) -> None:
        del spec


def _client(app, monkeypatch: pytest.MonkeyPatch, **env: str) -> httpx.AsyncClient:
    for key, value in env.items():
        monkeypatch.setenv(key, value)
    return httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://t"
    )


def test_gate_queues_until_slot_frees() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=1.0, queue_max=4)
        await gate.acquire("a")
        assert gate.active_tasks == 1
        queued = asyncio.create_task(gate.acquire("b"))
        await asyncio.sleep(0)
        assert gate.active_tasks == 1
        assert gate.queue_depth == 1
        gate.release("a")
        await asyncio.wait_for(queued, timeout=1.0)
        assert gate.active_tasks == 1
        gate.release("b")
        assert gate.active_tasks == 0
        assert gate.queue_depth == 0

    asyncio.run(run())


def test_gate_queue_full_rejects_before_waiting() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=10.0, queue_max=1)
        await gate.acquire("a")
        queued = asyncio.create_task(gate.acquire("b"))
        await asyncio.sleep(0)
        with pytest.raises(GpuQueueFullError):
            await gate.acquire("c")
        queued.cancel()
        with pytest.raises(asyncio.CancelledError):
            await queued
        gate.release("a")

    asyncio.run(run())


def test_gate_queue_max_zero_is_unlimited() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=10.0, queue_max=0)
        await gate.acquire("a")
        tasks = [asyncio.create_task(gate.acquire(f"q{i}")) for i in range(20)]
        await asyncio.sleep(0)
        assert gate.queue_depth == 20
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
        assert gate.queue_depth == 0
        gate.release("a")
        assert gate.active_tasks == 0

    asyncio.run(run())


def test_gate_zero_timeout_does_not_enqueue() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=0, queue_max=4)
        await gate.acquire("a")
        with pytest.raises(GpuBusyError):
            await gate.acquire("b")
        assert gate.queue_depth == 0
        gate.release("a")

    asyncio.run(run())


def test_background_submit_holds_slot_until_done() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=1.0, queue_max=4)
        started = threading.Event()
        release = threading.Event()

        async def body() -> str:
            started.set()
            while not release.is_set():
                await asyncio.sleep(0.01)
            return "ok"

        task = gate.submit_background("job", body)
        for _ in range(100):
            if started.is_set():
                break
            await asyncio.sleep(0.01)
        assert started.is_set()
        assert gate.active_tasks == 1
        assert gate.queue_depth == 0
        release.set()
        assert await asyncio.wait_for(task, timeout=1.0) == "ok"
        assert gate.active_tasks == 0

    asyncio.run(run())


class _OverrideEngine(_BaseEngine):
    def __init__(self) -> None:
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/chat/completions")
        async def overridden_chat(request: Request) -> dict:
            del request
            self.started.set()
            await self.release.wait()
            return {"object": "chat.completion", "choices": []}


def test_overridden_standard_route_is_gated(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "0")
        engine = _OverrideEngine()
        app = build_app(engine, serve_capabilities=["openai.chat"])
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(client.post("/v1/chat/completions", json={}))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            health = (await client.get("/health")).json()
            assert health["active_tasks"] == 1
            assert health["gated_routes"] == [
                {"method": "POST", "path": "/v1/chat/completions"}
            ]
            second = await client.post("/v1/chat/completions", json={})
            assert second.status_code == 429
            assert second.json()["error"]["code"] == "rate_limit_exceeded"
            engine.release.set()
            assert (await asyncio.wait_for(first, timeout=1.0)).status_code == 200

    asyncio.run(run())


class _CustomEngine(_BaseEngine):
    def __init__(self) -> None:
        self.calls = 0
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/custom")
        async def custom() -> dict:
            self.calls += 1
            self.started.set()
            await self.release.wait()
            return {"ok": True}

        return [("POST", "/v1/custom")]


def test_declared_custom_route_is_gated(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "0")
        engine = _CustomEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(client.post("/v1/custom"))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            second = await client.post("/v1/custom")
            assert second.status_code == 429
            assert second.json()["error"]["code"] == "rate_limit_exceeded"
            assert engine.calls == 1
            engine.release.set()
            assert (await asyncio.wait_for(first, timeout=1.0)).status_code == 200

    asyncio.run(run())


class _UndeclaredEngine(_BaseEngine):
    def __init__(self) -> None:
        self.calls = 0
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/custom")
        async def custom() -> dict:
            self.calls += 1
            if self.calls == 2:
                self.started.set()
            await self.release.wait()
            return {"ok": True}


def test_undeclared_custom_route_is_not_gated(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        engine = _UndeclaredEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(client.post("/v1/custom"))
            second = asyncio.create_task(client.post("/v1/custom"))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            assert engine.calls == 2
            engine.release.set()
            responses = await asyncio.gather(first, second)
            assert [response.status_code for response in responses] == [200, 200]

    asyncio.run(run())


class _MissingDeclarationEngine(_BaseEngine):
    def register_routes(self, app) -> None:  # noqa: ANN001
        return [("POST", "/v1/not-registered")]


class _EchoEngine(_BaseEngine):
    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/echo")
        async def echo() -> dict:
            return {"ok": True}

        @app.websocket("/v1/test-ws")
        async def test_ws(websocket: WebSocket) -> None:
            await websocket.accept()
            await websocket.send_text("ok")
            await websocket.close()


class _SlowEchoEngine(_EchoEngine):
    def __init__(self) -> None:
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/echo")
        async def echo() -> dict:
            self.started.set()
            await self.release.wait()
            return {"ok": True}


class _WsHoldEngine(_EchoEngine):
    def __init__(self) -> None:
        self.release = threading.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.websocket("/v1/hold-ws")
        async def hold(websocket: WebSocket) -> None:
            await websocket.accept()
            while not self.release.is_set():
                await asyncio.sleep(0.01)
            await websocket.close()


def test_health_reports_idle_and_in_flight(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        engine = _SlowEchoEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            health = (await client.get("/health")).json()
            assert health["state"] == "idle"
            assert health["idle"] is True
            assert health["in_flight_requests"] == 0

            request = asyncio.create_task(client.post("/v1/echo"))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            health = (await client.get("/health")).json()
            assert health["in_flight_requests"] == 1
            assert health["idle"] is False
            assert health["state"] == "busy"
            engine.release.set()
            assert (await asyncio.wait_for(request, timeout=1.0)).status_code == 200

    asyncio.run(run())


def test_drain_rejects_new_requests_and_resumes(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        app = build_app(_EchoEngine(), serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            assert (await client.post("/__flashcli/drain")).status_code == 200
            rejected = await client.post("/v1/echo")
            assert rejected.status_code == 503
            assert rejected.json()["error"]["code"] == "draining"
            assert (await client.get("/health")).json()["state"] == "draining"
            assert (await client.post("/__flashcli/resume")).status_code == 200
            assert (await client.post("/v1/echo")).status_code == 200

    asyncio.run(run())


def test_drain_wait_returns_snapshot_when_inflight_finishes(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    async def run() -> None:
        engine = _SlowEchoEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            request = asyncio.create_task(client.post("/v1/echo"))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            drain = asyncio.create_task(
                client.post("/__flashcli/drain?wait=1&timeout_ms=1000")
            )
            await asyncio.sleep(0.02)
            assert not drain.done()
            engine.release.set()
            assert (await asyncio.wait_for(request, timeout=1.0)).status_code == 200
            response = await asyncio.wait_for(drain, timeout=1.0)
            assert response.status_code == 200
            payload = response.json()
            assert payload["drained"] is True
            assert payload["idle"] is True
            assert payload["state"] == "draining"
            assert payload["active_tasks"] == 0
            assert payload["in_flight_requests"] == 0
            assert (await client.post("/__flashcli/resume")).status_code == 200

    asyncio.run(run())


def test_drain_wait_times_out_while_busy(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        engine = _SlowEchoEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            request = asyncio.create_task(client.post("/v1/echo"))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            response = await client.post("/__flashcli/drain?wait=1&timeout_ms=50")
            assert response.status_code == 200
            payload = response.json()
            assert payload["drained"] is False
            assert payload["idle"] is False
            assert payload["in_flight_requests"] == 1
            engine.release.set()
            assert (await asyncio.wait_for(request, timeout=1.0)).status_code == 200
            assert (await client.post("/__flashcli/resume")).status_code == 200

    asyncio.run(run())


def test_drain_without_wait_preserves_legacy_response(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    async def run() -> None:
        app = build_app(_EchoEngine(), serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            response = await client.post("/__flashcli/drain")
            assert response.status_code == 200
            assert response.json() == {"status": "draining"}
            assert (await client.post("/__flashcli/resume")).status_code == 200

    asyncio.run(run())


def test_websocket_counts_as_in_flight(monkeypatch: pytest.MonkeyPatch) -> None:
    from fastapi.testclient import TestClient

    engine = _WsHoldEngine()
    app = build_app(engine, serve_capabilities=[])
    with TestClient(app) as client:
        with client.websocket_connect("/v1/hold-ws"):
            health = client.get("/health").json()
            assert health["in_flight_requests"] == 1
            assert health["idle"] is False
            assert health["state"] == "busy"
            engine.release.set()
        health = client.get("/health").json()
        assert health["in_flight_requests"] == 0


def test_drain_rejects_new_websocket(monkeypatch: pytest.MonkeyPatch) -> None:
    from fastapi.testclient import TestClient

    app = build_app(_EchoEngine(), serve_capabilities=[])
    with TestClient(app) as client:
        assert client.post("/__flashcli/drain").status_code == 200
        with pytest.raises(WebSocketDisconnect) as exc:
            with client.websocket_connect("/v1/test-ws") as websocket:
                websocket.receive_text()
        assert exc.value.code == 1013


def test_declared_route_must_be_registered() -> None:
    with pytest.raises(ValueError, match="were not registered"):
        build_app(_MissingDeclarationEngine(), serve_capabilities=[])


class _TemplateDeclarationEngine(_BaseEngine):
    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/jobs/{job_id}/run")
        async def run_job(job_id: str) -> dict:
            return {"job_id": job_id}

        return [("POST", "/v1/jobs/{job_id}/run")]


def test_declared_route_must_be_a_literal_path() -> None:
    with pytest.raises(ValueError, match="literal path"):
        build_app(_TemplateDeclarationEngine(), serve_capabilities=[])


class _HostRouteShadowEngine(_BaseEngine):
    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.get("/health")
        async def health() -> dict:
            return {"status": "shadow"}

        @app.get("/v1/models")
        async def models() -> dict:
            return {"object": "shadow", "data": []}

        @app.get("/v1/models/{model_id}")
        async def model(model_id: str) -> dict:
            return {"shadow": model_id}

        return None


def test_bundle_cannot_shadow_host_health_and_models() -> None:
    from fastapi.testclient import TestClient

    app = build_app(_HostRouteShadowEngine(), serve_capabilities=[])
    with TestClient(app) as client:
        health = client.get("/health").json()
        assert health["status"] == "ok"
        assert "idle" in health and "active_tasks" in health
        models = client.get("/v1/models").json()
        assert models["object"] == "list"
        assert models["data"][0]["id"] == "m"
        single = client.get("/v1/models/m")
        assert single.status_code == 200
        assert single.json().get("id") == "m", single.json()
        assert "shadow" not in single.json()


class _StandardJobEngine(_BaseEngine):
    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/chat/completions")
        async def overridden_chat() -> dict:
            return {"ok": True}

        return [("POST", "/v1/chat/completions", "job")]


def test_standard_route_cannot_be_declared_as_a_job() -> None:
    with pytest.raises(ValueError, match="standard route"):
        build_app(_StandardJobEngine(), serve_capabilities=["openai.chat"])


def test_health_publishes_admission_headers(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("FLASHCLI_SERVE_QUEUE_MAX", raising=False)
    monkeypatch.delenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", raising=False)

    async def run() -> None:
        app = build_app(_BaseEngine(), serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            response = await client.get("/health")
            assert response.headers["x-flashcli-active-tasks"] == "0"
            assert response.headers["x-flashcli-queue-depth"] == "0"
            assert response.headers["x-flashcli-queue-max"] == "16"
            # /health is exempt from in-flight counting: the headers must match
            # the body's current counters instead of subtracting a phantom request.
            assert response.headers["x-flashcli-in-flight"] == str(
                response.json()["in_flight_requests"]
            )
            assert response.headers["x-flashcli-idle"] == "1"

    asyncio.run(run())


class _BackgroundEngine(_BaseEngine):
    def __init__(self) -> None:
        self.started = threading.Event()
        self.release = threading.Event()
        self.calls = 0

    async def chat_async(self, req) -> ChatResult:  # noqa: ANN001
        del req
        self.calls += 1
        self.started.set()
        while not self.release.is_set():
            await asyncio.sleep(0.01)
        return ChatResult(
            content="ok",
            usage={"prompt_tokens": 1, "completion_tokens": 1},
        )


def test_background_responses_queue_instead_of_failing(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "1")
        engine = _BackgroundEngine()
        app = build_app(engine, serve_capabilities=["openai.responses"])
        async with _client(app, monkeypatch) as client:
            first = await client.post(
                "/v1/responses", json={"input": "a", "background": True}
            )
            second = await client.post(
                "/v1/responses", json={"input": "b", "background": True}
            )
            assert first.status_code == 200
            assert second.status_code == 200
            for _ in range(100):
                health = (await client.get("/health")).json()
                if health["active_tasks"] == 1 and health["queue_depth"] == 1:
                    break
                await asyncio.sleep(0.01)
            assert health["active_tasks"] == 1
            assert health["queue_depth"] == 1
            engine.release.set()
            for _ in range(100):
                health = (await client.get("/health")).json()
                if health["active_tasks"] == 0 and health["queue_depth"] == 0:
                    break
                await asyncio.sleep(0.01)
            assert health["active_tasks"] == 0
            assert health["queue_depth"] == 0

    asyncio.run(run())


def test_background_submit_rejects_full_queue(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "1")
        monkeypatch.setenv("FLASHCLI_SERVE_QUEUE_MAX", "1")
        engine = _BackgroundEngine()
        app = build_app(engine, serve_capabilities=["openai.responses"])
        async with _client(app, monkeypatch) as client:
            assert (
                await client.post(
                    "/v1/responses", json={"input": "a", "background": True}
                )
            ).status_code == 200
            assert (
                await client.post(
                    "/v1/responses", json={"input": "b", "background": True}
                )
            ).status_code == 200
            third = await client.post(
                "/v1/responses", json={"input": "c", "background": True}
            )
            assert third.status_code == 429
            assert third.json()["error"]["code"] == "queue_full"
            engine.release.set()

    asyncio.run(run())


def test_chat_completion_reports_queue_full(monkeypatch: pytest.MonkeyPatch) -> None:
    """Every gated route reports queue_full, including host-owned chat."""

    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "10")
        monkeypatch.setenv("FLASHCLI_SERVE_QUEUE_MAX", "1")
        engine = _BackgroundEngine()
        app = build_app(engine, serve_capabilities=["openai.chat"])
        body = {"messages": [{"role": "user", "content": "hi"}]}
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(
                client.post("/v1/chat/completions", json=body)
            )
            for _ in range(100):
                if engine.started.is_set():
                    break
                await asyncio.sleep(0.01)
            assert engine.started.is_set()

            queued = asyncio.create_task(
                client.post("/v1/chat/completions", json=body)
            )
            for _ in range(100):
                health = (await client.get("/health")).json()
                if health["queue_depth"] == 1:
                    break
                await asyncio.sleep(0.01)
            assert health["queue_depth"] == 1

            third = await client.post("/v1/chat/completions", json=body)
            assert third.status_code == 429
            assert third.json()["error"]["code"] == "queue_full"
            assert third.headers["retry-after"] == "5"

            engine.release.set()
            assert (await first).status_code == 200
            assert (await queued).status_code == 200

    asyncio.run(run())


def test_canceling_a_queued_background_job_releases_its_position() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=1.0, queue_max=4)
        await gate.acquire("running")
        queued = gate.submit_background("queued", asyncio.sleep)
        await asyncio.sleep(0)
        assert gate.queue_depth == 1
        queued.cancel()
        with pytest.raises(asyncio.CancelledError):
            await queued
        assert gate.queue_depth == 0
        assert gate.active_tasks == 1
        gate.release("running")

    asyncio.run(run())


def test_gate_shutdown_drains_running_task() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=1.0, queue_max=4)
        await gate.acquire("a")
        stop = asyncio.create_task(gate.shutdown(timeout=0.2))
        await asyncio.sleep(0.05)
        assert not stop.done()
        gate.release("a")
        await asyncio.wait_for(stop, timeout=1.0)
        assert gate.active_tasks == 0
        with pytest.raises(GpuBusyError):
            await gate.acquire("b")

    asyncio.run(run())


class _StreamingOverrideEngine(_BaseEngine):
    def __init__(self) -> None:
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        from starlette.responses import StreamingResponse

        @app.post("/v1/chat/completions")
        async def overridden_chat() -> StreamingResponse:
            async def body():
                self.started.set()
                await self.release.wait()
                yield b"data: [DONE]\n\n"

            return StreamingResponse(body(), media_type="text/event-stream")


def test_streaming_override_holds_slot_until_stream_ends(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "0")
        engine = _StreamingOverrideEngine()
        app = build_app(engine, serve_capabilities=["openai.chat"])
        async with _client(app, monkeypatch) as client:
            async def consume():
                async with client.stream(
                    "POST", "/v1/chat/completions", json={}
                ) as response:
                    assert response.status_code == 200
                    return b"".join([chunk async for chunk in response.aiter_raw()])

            first = asyncio.create_task(consume())
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            second = await client.post("/v1/chat/completions", json={})
            assert second.status_code == 429
            engine.release.set()
            assert b"[DONE]" in await asyncio.wait_for(first, timeout=1.0)

    asyncio.run(run())


class _JobEngine(_BaseEngine):
    def __init__(self) -> None:
        self.job_started = threading.Event()
        self.release = threading.Event()
        self.jobs = 0

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/jobs")
        async def create_job(request: Request) -> dict:
            self.jobs += 1
            job_id = f"job-{self.jobs}"
            gate = request.app.state.inference_gate

            async def body() -> None:
                self.job_started.set()
                while not self.release.is_set():
                    await asyncio.sleep(0.01)

            gate.submit_background(job_id, body)
            return {"id": job_id, "status": "queued"}

        return [("POST", "/v1/jobs", "job")]


def test_job_scoped_route_is_not_request_gated(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_QUEUE_MAX", "4")
        engine = _JobEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            first = await client.post("/v1/jobs", json={})
            assert first.status_code == 200
            for _ in range(100):
                if engine.job_started.is_set():
                    break
                await asyncio.sleep(0.01)
            assert engine.job_started.is_set()
            health = (await client.get("/health")).json()
            assert health["active_tasks"] == 1
            # The create request itself is not gated: submitting a queued job
            # succeeds even while the first job holds the only slot.
            second = await client.post("/v1/jobs", json={})
            assert second.status_code == 200
            health = (await client.get("/health")).json()
            assert health["queue_depth"] == 1
            engine.release.set()
            for _ in range(100):
                health = (await client.get("/health")).json()
                if health["active_tasks"] == 0 and health["queue_depth"] == 0:
                    break
                await asyncio.sleep(0.01)
            assert health["active_tasks"] == 0
            assert health["queue_depth"] == 0

    asyncio.run(run())


def test_gate_defaults_recover_from_invalid_env(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "not-a-number")
    monkeypatch.setenv("FLASHCLI_SERVE_QUEUE_MAX", "not-a-number")
    assert default_busy_timeout_sec() == 30.0
    assert default_queue_max() == 16


def test_shutdown_cancels_queued_waiters() -> None:
    async def run() -> None:
        gate = InferenceGate(limit=1, busy_timeout=10.0, queue_max=4)
        await gate.acquire("a")
        queued = asyncio.create_task(gate.acquire("b"))
        await asyncio.sleep(0)
        assert gate.queue_depth == 1
        await gate.shutdown(timeout=0.1)
        with pytest.raises(asyncio.CancelledError):
            await queued
        assert gate.queue_depth == 0
        gate.release("a")

    asyncio.run(run())


class _DeclaredQueueEngine(_BaseEngine):
    def __init__(self) -> None:
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    def register_routes(self, app) -> None:  # noqa: ANN001
        @app.post("/v1/custom")
        async def custom() -> dict:
            self.started.set()
            await self.release.wait()
            return {"ok": True}

        return [("POST", "/v1/custom")]


def test_declared_route_reports_queue_full(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "10")
        monkeypatch.setenv("FLASHCLI_SERVE_QUEUE_MAX", "1")
        engine = _DeclaredQueueEngine()
        app = build_app(engine, serve_capabilities=[])
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(client.post("/v1/custom"))
            await asyncio.wait_for(engine.started.wait(), timeout=1.0)
            queued = asyncio.create_task(client.post("/v1/custom"))
            for _ in range(100):
                health = (await client.get("/health")).json()
                if health["queue_depth"] == 1:
                    break
                await asyncio.sleep(0.01)
            assert health["queue_depth"] == 1
            third = await client.post("/v1/custom")
            assert third.status_code == 429
            assert third.json()["error"]["code"] == "queue_full"
            assert third.headers["retry-after"] == "5"
            engine.release.set()
            assert (await asyncio.wait_for(first, timeout=1.0)).status_code == 200
            assert (await asyncio.wait_for(queued, timeout=1.0)).status_code == 200

    asyncio.run(run())


class _HoldStreamEngine(_BaseEngine):
    def __init__(self) -> None:
        self.started = threading.Event()
        self.release = threading.Event()

    def chat_stream(self, request):  # noqa: ANN001
        del request
        self.started.set()
        while not self.release.is_set():
            time.sleep(0.01)
        yield ChatChunk(content_delta="hello", finish_reason="stop")

    def chat(self, request) -> ChatResult:  # noqa: ANN001
        del request
        return ChatResult(content="hello", usage={"prompt_tokens": 1})


async def _consume_stream(client, path: str, body: dict) -> str:
    async with client.stream("POST", path, json=body) as response:
        assert response.status_code == 200
        return b"".join([chunk async for chunk in response.aiter_raw()]).decode()


def _fill_stream_queue(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC", "10")
    monkeypatch.setenv("FLASHCLI_SERVE_QUEUE_MAX", "1")


def test_chat_stream_reports_queue_full(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        _fill_stream_queue(monkeypatch)
        engine = _HoldStreamEngine()
        app = build_app(engine, serve_capabilities=["openai.chat"])
        body = {"messages": [{"role": "user", "content": "hi"}], "stream": True}
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(_consume_stream(client, "/v1/chat/completions", body))
            for _ in range(100):
                if engine.started.is_set():
                    break
                await asyncio.sleep(0.01)
            assert engine.started.is_set()
            queued = asyncio.create_task(_consume_stream(client, "/v1/chat/completions", body))
            for _ in range(100):
                if (await client.get("/health")).json()["queue_depth"] == 1:
                    break
                await asyncio.sleep(0.01)
            third = await client.post("/v1/chat/completions", json=body)
            assert third.status_code == 429
            assert third.json()["error"]["code"] == "queue_full"
            engine.release.set()
            assert '"content": "hello"' in await asyncio.wait_for(first, timeout=2.0)
            assert '"content": "hello"' in await asyncio.wait_for(queued, timeout=2.0)

    asyncio.run(run())


def test_completions_stream_reports_queue_full(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        _fill_stream_queue(monkeypatch)
        engine = _HoldStreamEngine()
        app = build_app(engine, serve_capabilities=["openai.completions"])
        body = {"prompt": "hi", "stream": True}
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(_consume_stream(client, "/v1/completions", body))
            for _ in range(100):
                if engine.started.is_set():
                    break
                await asyncio.sleep(0.01)
            assert engine.started.is_set()
            queued = asyncio.create_task(_consume_stream(client, "/v1/completions", body))
            for _ in range(100):
                if (await client.get("/health")).json()["queue_depth"] == 1:
                    break
                await asyncio.sleep(0.01)
            third = await _consume_stream(client, "/v1/completions", body)
            assert '"code": "queue_full"' in third
            engine.release.set()
            assert '"text": "hello"' in await asyncio.wait_for(first, timeout=2.0)
            assert '"text": "hello"' in await asyncio.wait_for(queued, timeout=2.0)

    asyncio.run(run())


def test_responses_stream_reports_queue_full(monkeypatch: pytest.MonkeyPatch) -> None:
    async def run() -> None:
        _fill_stream_queue(monkeypatch)
        engine = _HoldStreamEngine()
        app = build_app(engine, serve_capabilities=["openai.responses"])
        body = {"input": "hi", "stream": True}
        async with _client(app, monkeypatch) as client:
            first = asyncio.create_task(_consume_stream(client, "/v1/responses", body))
            for _ in range(100):
                if engine.started.is_set():
                    break
                await asyncio.sleep(0.01)
            assert engine.started.is_set()
            queued = asyncio.create_task(_consume_stream(client, "/v1/responses", body))
            for _ in range(100):
                if (await client.get("/health")).json()["queue_depth"] == 1:
                    break
                await asyncio.sleep(0.01)
            third = await _consume_stream(client, "/v1/responses", body)
            assert '"code": "queue_full"' in third
            engine.release.set()
            assert "response.completed" in await asyncio.wait_for(first, timeout=2.0)
            assert "response.completed" in await asyncio.wait_for(queued, timeout=2.0)

    asyncio.run(run())


class _BadDeclarationEngine(_BaseEngine):
    def __init__(self, declared) -> None:  # noqa: ANN001
        self.declared = declared

    def register_routes(self, app) -> None:  # noqa: ANN001
        del app
        return self.declared


@pytest.mark.parametrize(
    ("declared", "match"),
    [
        ("POST /v1/custom", "must return None"),
        ([("POST",)], "must be \\(method, path\\)"),
        ([("POST", "relative")], "invalid gated route"),
        ([("POST", "/v1/custom", "forever")], "invalid hold"),
    ],
)
def test_invalid_declared_routes_fail_startup(declared, match: str) -> None:
    with pytest.raises(ValueError, match=match):
        build_app(_BadDeclarationEngine(declared), serve_capabilities=[])
