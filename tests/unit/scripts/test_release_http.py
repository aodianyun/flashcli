from __future__ import annotations

import hashlib
import http.client
import io
import urllib.error

import pytest

import release_http


class _Response:
    def __init__(self, actions: list[object]):
        self._actions = list(actions)

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return False

    def read(self, _size: int = -1):
        action = self._actions.pop(0) if self._actions else b""
        if isinstance(action, BaseException):
            raise action
        return action


def _patch_urlopen(monkeypatch, responses: list[object]):
    actions = list(responses)
    calls = {"count": 0}

    def fake_urlopen(_request, timeout=None):
        calls["count"] += 1
        if not actions:
            raise AssertionError("unexpected extra urlopen call")
        item = actions.pop(0)
        if isinstance(item, BaseException):
            raise item
        if callable(item):
            return item()
        return item

    monkeypatch.setattr(release_http.urllib.request, "urlopen", fake_urlopen)
    return calls


def test_request_bytes_retries_incomplete_read(monkeypatch) -> None:
    sleeps: list[float] = []
    calls = _patch_urlopen(
        monkeypatch,
        [
            _Response([http.client.IncompleteRead(b"part", 10)]),
            _Response([b"complete"]),
        ],
    )
    data = release_http.request_bytes(
        "https://example.invalid/file?access_token=secret",
        sleep=sleeps.append,
    )
    assert data == b"complete"
    assert calls["count"] == 2
    assert sleeps == [0.5]


def test_request_json_retries_truncated_payload(monkeypatch) -> None:
    _patch_urlopen(
        monkeypatch,
        [
            _Response([b'{"a":']),
            _Response([b'{"a": 1}']),
        ],
    )
    assert release_http.request_json(
        "https://example.invalid/api", sleep=lambda _value: None
    ) == {"a": 1}


def test_download_digest_retries_and_hashes_stream(monkeypatch) -> None:
    _patch_urlopen(
        monkeypatch,
        [
            _Response([http.client.IncompleteRead(b"x", 5)]),
            _Response([b"hello ", b"world", b""]),
        ],
    )
    digest = release_http.download_digest(
        "https://example.invalid/asset",
        chunk_size=4,
        sleep=lambda _value: None,
    )
    assert digest == hashlib.sha256(b"hello world").hexdigest()


def test_retryable_http_error_is_retried(monkeypatch) -> None:
    def http_error(code: int) -> urllib.error.HTTPError:
        return urllib.error.HTTPError(
            "https://example.invalid/api",
            code,
            "error",
            hdrs={},
            fp=io.BytesIO(b'{"message":"temporary"}'),
        )

    calls = _patch_urlopen(
        monkeypatch,
        [
            http_error(503),
            _Response([b'{"ok": true}']),
        ],
    )
    assert release_http.request_json(
        "https://example.invalid/api", sleep=lambda _value: None
    ) == {"ok": True}
    assert calls["count"] == 2


def test_non_retryable_http_error_preserves_status_and_redacts_query(monkeypatch) -> None:
    calls = _patch_urlopen(
        monkeypatch,
        [
            urllib.error.HTTPError(
                "https://gitee.com/api?access_token=secret",
                404,
                "not found",
                hdrs={},
                fp=io.BytesIO(b'{"message":"Not Found"}'),
            )
        ],
    )
    with pytest.raises(release_http.ReleaseHTTPError) as excinfo:
        release_http.request_json(
            "https://gitee.com/api?access_token=secret",
            sleep=lambda _value: None,
        )
    assert excinfo.value.status_code == 404
    assert "secret" not in str(excinfo.value)
    assert "HTTP 404" in str(excinfo.value)
    assert calls["count"] == 1


def test_mutating_request_is_not_retried_after_server_response(monkeypatch) -> None:
    def http_error(code: int) -> urllib.error.HTTPError:
        return urllib.error.HTTPError(
            "https://example.invalid/api",
            code,
            "error",
            hdrs={},
            fp=io.BytesIO(b'{"message":"temporary"}'),
        )

    calls = _patch_urlopen(monkeypatch, [http_error(503)])
    with pytest.raises(release_http.ReleaseHTTPError, match="HTTP 503"):
        release_http.request_json(
            "https://example.invalid/api",
            method="POST",
            data=b"{}",
            attempts=4,
            sleep=lambda _value: None,
        )
    assert calls["count"] == 1


def test_display_url_strips_credentials_query_and_fragment() -> None:
    url = "https://oauth2:secret@gitee.com/api/v5/repos/x?access_token=token#fragment"
    assert release_http.display_url(url) == "https://gitee.com/api/v5/repos/x"
