"""Host routes for the asynchronous openai.audios / openai.music job APIs."""

from __future__ import annotations

import pytest

import fastapi  # noqa: F401
import httpx  # noqa: F401

from fastapi import HTTPException
from fastapi.testclient import TestClient

from flashcli_bundle.infer.serve.app import build_app
from flashcli_bundle.protocol import AudioContent, AudioRequest, MusicRequest

# (capability, collection, job object, create, list, get, download, delete)
APIS = [
    ("openai.audios", "/v1/audios", "audio",
     "create_audio", "list_audios", "get_audio", "download_audio", "delete_audio"),
    ("openai.music", "/v1/music", "music",
     "create_music", "list_music", "get_music", "download_music", "delete_music"),
]


class JobEngine:
    """In-memory engine implementing both job APIs with the same store."""

    model_id = "fake-audio"

    def __init__(self) -> None:
        self.jobs: dict[str, dict] = {}
        self.content: dict[str, AudioContent | bytes] = {}
        self.requests: list[AudioRequest | MusicRequest] = []
        self.seq = 0

    def load(self, checkpoint, preset, **options) -> None:  # noqa: ANN001
        pass

    def warmup(self, spec: str | None) -> None:
        pass

    def _create(self, prefix: str, request) -> dict:  # noqa: ANN001
        if request.prompt == "reject":
            raise HTTPException(400, "unsupported parameter: steps")
        self.requests.append(request)
        self.seq += 1
        job_id = f"{prefix}_{self.seq}"
        self.jobs[job_id] = {
            "id": job_id,
            "status": "completed",
            "model": request.model,
            "seconds": request.seconds,
        }
        self.content[job_id] = AudioContent(data=b"ID3audio", media_type="audio/mpeg")
        return dict(self.jobs[job_id])

    def _list(self) -> list[dict]:
        return [dict(job) for job in reversed(list(self.jobs.values()))]

    def _get(self, job_id: str) -> dict:
        return dict(self.jobs[job_id])

    def _download(self, job_id: str):  # noqa: ANN202
        if job_id not in self.jobs:
            raise KeyError(job_id)
        return self.content[job_id]

    def _delete(self, job_id: str) -> bool:
        if job_id not in self.jobs:
            raise KeyError(job_id)
        if self.jobs[job_id]["status"] == "in_progress":
            return False
        del self.jobs[job_id]
        self.content.pop(job_id, None)
        return True

    def create_audio(self, request: AudioRequest) -> dict:
        return self._create("audio", request)

    def create_music(self, request: MusicRequest) -> dict:
        return self._create("music", request)

    list_audios = list_music = _list
    get_audio = get_music = _get
    download_audio = download_music = _download
    delete_audio = delete_music = _delete


def client_for(caps: list[str], engine: JobEngine | None = None) -> TestClient:
    return TestClient(build_app(engine or JobEngine(), serve_capabilities=caps))


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_job_lifecycle(api) -> None:  # noqa: ANN001
    cap, path, obj = api[0], api[1], api[2]
    with client_for([cap]) as client:
        created = client.post(path, json={"model": "acme/m", "prompt": "rain", "seconds": 5})
        assert created.status_code == 200, created.text
        job = created.json()
        assert job["object"] == obj
        assert job["status"] == "completed"
        assert isinstance(job["created_at"], int)
        job_id = job["id"]

        assert client.get(f"{path}/{job_id}").json()["object"] == obj
        content = client.get(f"{path}/{job_id}/content")
        assert content.status_code == 200
        assert content.headers["content-type"] == "audio/mpeg"
        assert content.content == b"ID3audio"

        client.post(path, json={"prompt": "second"})
        listing = client.get(path, params={"limit": 1}).json()
        assert listing["object"] == "list"
        assert len(listing["data"]) == 1 and listing["has_more"] is True
        assert all(item["object"] == obj for item in client.get(path).json()["data"])

        deleted = client.delete(f"{path}/{job_id}").json()
        assert deleted == {"id": job_id, "object": f"{obj}.deleted", "deleted": True}
        for method, sub in (("GET", ""), ("GET", "/content"), ("DELETE", "")):
            response = client.request(method, f"{path}/{job_id}{sub}")
            assert response.status_code == 404
            assert response.json()["error"]["type"] == "invalid_request_error"


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_list_limit_validation(api) -> None:  # noqa: ANN001
    with client_for([api[0]]) as client:
        for bad in ("0", "101", "x"):
            assert client.get(api[1], params={"limit": bad}).status_code == 400


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_create_validation_and_bundle_errors(api) -> None:  # noqa: ANN001
    with client_for([api[0]]) as client:
        for body in (
            {"prompt": "x", "seconds": "long"},
            {"prompt": "x", "seconds": 0},
            {"prompt": "x", "seconds": True},
            {"prompt": "x", "response_format": {"a": 1}},
        ):
            assert client.post(api[1], json=body).status_code == 400, body
        response = client.post(api[1], json={"prompt": "reject"})
        assert response.status_code == 400
        assert response.json()["error"]["message"] == "unsupported parameter: steps"
        assert client.post(api[1], json=["not", "an", "object"]).status_code == 400


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_in_progress_delete_returns_false(api) -> None:  # noqa: ANN001
    engine = JobEngine()
    with client_for([api[0]], engine) as client:
        job_id = client.post(api[1], json={"prompt": "x"}).json()["id"]
        engine.jobs[job_id]["status"] = "in_progress"
        assert client.delete(f"{api[1]}/{job_id}").json()["deleted"] is False


def test_audio_request_mapping_json_and_multipart() -> None:
    engine = JobEngine()
    with client_for(["openai.audios"], engine) as client:
        client.post(
            "/v1/audios",
            json={
                "model": "acme/sfx",
                "prompt": "thunder",
                "seconds": 2.5,
                "response_format": "wav",
                "negative_prompt": "music",
                "seed": 7,
                "dropped": None,
            },
        )
        req = engine.requests[-1]
        assert isinstance(req, AudioRequest)
        assert (req.model, req.prompt, req.seconds, req.response_format) == (
            "acme/sfx", "thunder", 2.5, "wav",
        )
        assert req.input_reference is None
        assert req.extras == {"negative_prompt": "music", "seed": 7}

        client.post(
            "/v1/audios",
            data={"model": "acme/sfx", "prompt": "variation", "seconds": "3", "seed": "9"},
            files={"input_reference": ("ref.wav", b"RIFFref", "audio/wav")},
        )
        req = engine.requests[-1]
        assert req.seconds == 3.0
        assert req.input_reference == b"RIFFref"
        assert req.extras == {"seed": "9"}


def test_music_request_mapping_json_and_multipart() -> None:
    engine = JobEngine()
    with client_for(["openai.music"], engine) as client:
        client.post(
            "/v1/music",
            json={
                "model": "acme/music",
                "prompt": "synth-pop",
                "lyrics": "[verse]\nla la",
                "instrumental": False,
                "seconds": 60,
                "response_format": "mp3",
                "bitrate": 256000,
            },
        )
        req = engine.requests[-1]
        assert isinstance(req, MusicRequest)
        assert (req.prompt, req.lyrics, req.instrumental, req.seconds, req.response_format) == (
            "synth-pop", "[verse]\nla la", False, 60.0, "mp3",
        )
        assert req.extras == {"bitrate": 256000}

        client.post("/v1/music", json={"lyrics": "only lyrics"})
        req = engine.requests[-1]
        assert (req.prompt, req.lyrics, req.instrumental) == ("", "only lyrics", None)

        client.post(
            "/v1/music",
            data={"prompt": "ambient", "instrumental": "true"},
            files={"input_reference": ("ref.mp3", b"ID3ref", "audio/mpeg")},
        )
        req = engine.requests[-1]
        assert req.instrumental is True
        assert req.input_reference == b"ID3ref"

        response = client.post("/v1/music", json={"prompt": "x", "instrumental": "maybe"})
        assert response.status_code == 400
        assert client.post("/v1/music", json={"prompt": "x", "lyrics": ["a"]}).status_code == 400


def test_capabilities_are_independent() -> None:
    with client_for(["openai.audios"]) as client:
        assert client.post("/v1/music", json={"prompt": "x"}).status_code == 404
        assert client.post("/v1/audios", json={"prompt": "x"}).status_code == 200
    with client_for(["openai.music"]) as client:
        assert client.post("/v1/audios", json={"prompt": "x"}).status_code == 404
        assert client.get("/v1/music").status_code == 200


def test_bytes_download_uses_octet_stream_and_bad_content_is_500() -> None:
    engine = JobEngine()
    with client_for(["openai.audios"], engine) as client:
        job_id = client.post("/v1/audios", json={"prompt": "x"}).json()["id"]
        engine.content[job_id] = b"raw"
        response = client.get(f"/v1/audios/{job_id}/content")
        assert response.headers["content-type"] == "application/octet-stream"
        engine.content[job_id] = AudioContent(data=b"x", media_type="")
        assert client.get(f"/v1/audios/{job_id}/content").status_code == 500
        engine.content[job_id] = "not bytes"  # type: ignore[assignment]
        assert client.get(f"/v1/audios/{job_id}/content").status_code == 500


def test_create_without_id_is_500() -> None:
    class NoId(JobEngine):
        def create_audio(self, request: AudioRequest) -> dict:
            return {"status": "completed"}

    with client_for(["openai.audios"], NoId()) as client:
        assert client.post("/v1/audios", json={"prompt": "x"}).status_code == 500


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_unparsable_body_has_no_code_or_param(api) -> None:  # noqa: ANN001
    with client_for([api[0]]) as client:
        response = client.post(
            api[1],
            content=b'{"prompt": oops-secret',
            headers={"content-type": "application/json"},
        )
        assert response.status_code == 400
        error = response.json()["error"]
        assert error["code"] is None
        assert error["param"] is None
        assert error["type"] == "invalid_request_error"
        assert "oops-secret" not in response.text
        # Only JSON and multipart are documented shapes. A urlencoded body has
        # no route through flashserver's model resolution, so it is not a form.
        urlencoded = client.post(
            api[1],
            content=b"prompt=form",
            headers={"content-type": "application/x-www-form-urlencoded"},
        )
        assert urlencoded.status_code == 400
        assert urlencoded.json()["error"]["code"] is None


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_null_model_is_empty_not_the_string_none(api) -> None:  # noqa: ANN001
    engine = JobEngine()
    with client_for([api[0]], engine) as client:
        assert client.post(api[1], json={"prompt": "x", "model": None}).status_code == 200
        assert engine.requests[-1].model == ""


@pytest.mark.parametrize("api", APIS, ids=[a[0] for a in APIS])
def test_non_string_prompt_and_model_are_rejected(api) -> None:  # noqa: ANN001
    engine = JobEngine()
    with client_for([api[0]], engine) as client:
        for body, field in (
            ({"prompt": 5}, "prompt"),
            ({"prompt": ["a"]}, "prompt"),
            ({"prompt": "x", "model": 5}, "model"),
            ({"prompt": "x", "model": {"id": "m"}}, "model"),
        ):
            response = client.post(api[1], json=body)
            assert response.status_code == 400, body
            error = response.json()["error"]
            assert error["type"] == "invalid_request_error"
            assert field in error["message"], (body, error)
        assert engine.requests == []
