#!/usr/bin/env python3
"""Retrying HTTP transport shared by release publication helpers."""

from __future__ import annotations

import hashlib
import http.client
import json
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Callable, Mapping


class ReleaseHTTPError(RuntimeError):
    """Non-retryable or exhausted HTTP failure without leaking query secrets."""

    def __init__(self, message: str, *, status_code: int | None = None) -> None:
        super().__init__(message)
        self.status_code = status_code


def display_url(url: str) -> str:
    """Return scheme://host/path without query or userinfo for safe logging."""

    parsed = urllib.parse.urlsplit(url)
    host = parsed.hostname or ""
    if parsed.port:
        host = f"{host}:{parsed.port}"
    return urllib.parse.urlunsplit((parsed.scheme, host, parsed.path, "", ""))


def _http_error_message(exc: urllib.error.HTTPError, description: str) -> str:
    message = ""
    try:
        body = exc.read()
        parsed = json.loads(body.decode("utf-8", "replace"))
        if isinstance(parsed, dict):
            message = str(parsed.get("message") or parsed.get("error") or "")
    except Exception:
        message = ""
    detail = f": {message}" if message else ""
    return f"{description}: HTTP {exc.code}{detail}"


def _retryable_http_error(exc: urllib.error.HTTPError, message: str) -> bool:
    if exc.code == 429 or exc.code >= 500:
        return True
    return exc.code == 403 and ("rate" in message.lower() or "limit" in message.lower())


def _read_response(url: str, *, method: str, headers: Mapping[str, str], data: bytes | None, timeout: float) -> bytes:
    request = urllib.request.Request(
        url,
        data=data,
        method=method,
        headers=dict(headers),
    )
    with urllib.request.urlopen(request, timeout=timeout) as response:
        return response.read()


def _download_digest_once(
    url: str,
    *,
    headers: Mapping[str, str],
    timeout: float,
    chunk_size: int,
) -> str:
    request = urllib.request.Request(url, headers=dict(headers))
    digest = hashlib.sha256()
    with urllib.request.urlopen(request, timeout=timeout) as response:
        while True:
            chunk = response.read(chunk_size)
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def _retry(
    operation: Callable[[], Any],
    *,
    description: str,
    attempts: int,
    backoff: float,
    sleep: Callable[[float], None],
    retry_value_errors: bool = False,
) -> Any:
    if attempts < 1:
        raise ValueError("attempts must be at least 1")
    for attempt in range(attempts):
        try:
            return operation()
        except urllib.error.HTTPError as exc:
            message = _http_error_message(exc, description)
            if _retryable_http_error(exc, message) and attempt + 1 < attempts:
                sleep(backoff * (2**attempt))
                continue
            raise ReleaseHTTPError(message, status_code=exc.code) from None
        except ValueError as exc:
            if not retry_value_errors:
                raise
            if attempt + 1 < attempts:
                sleep(backoff * (2**attempt))
                continue
            raise ReleaseHTTPError(
                f"{description}: {type(exc).__name__}: {exc}"
            ) from None
        except (
            urllib.error.URLError,
            TimeoutError,
            ConnectionError,
            http.client.HTTPException,
            OSError,
        ) as exc:
            if attempt + 1 < attempts:
                sleep(backoff * (2**attempt))
                continue
            raise ReleaseHTTPError(
                f"{description}: {type(exc).__name__}: {exc}"
            ) from None
    raise AssertionError("unreachable")


def _retry_safe_method(method: str) -> bool:
    # Mutating requests may have been committed before the response was lost;
    # retrying them blindly can create duplicate releases or attachments.
    return method.upper() in {"GET", "HEAD", "OPTIONS", "DELETE"}


def request_bytes(
    url: str,
    *,
    method: str = "GET",
    headers: Mapping[str, str] | None = None,
    data: bytes | None = None,
    timeout: float = 30.0,
    attempts: int = 4,
    backoff: float = 0.5,
    sleep: Callable[[float], None] = time.sleep,
) -> bytes:
    if attempts < 1:
        raise ValueError("attempts must be at least 1")
    description = f"{method} {display_url(url)}"
    retry_safe = _retry_safe_method(method)
    return _retry(
        lambda: _read_response(
            url,
            method=method,
            headers=headers or {},
            data=data,
            timeout=timeout,
        ),
        description=description,
        attempts=attempts if retry_safe else 1,
        backoff=backoff,
        sleep=sleep,
    )


def request_json(
    url: str,
    *,
    method: str = "GET",
    headers: Mapping[str, str] | None = None,
    data: bytes | None = None,
    timeout: float = 30.0,
    attempts: int = 4,
    backoff: float = 0.5,
    sleep: Callable[[float], None] = time.sleep,
) -> Any:
    if attempts < 1:
        raise ValueError("attempts must be at least 1")
    description = f"{method} {display_url(url)}"
    retry_safe = _retry_safe_method(method)

    def operation() -> Any:
        raw = _read_response(
            url,
            method=method,
            headers=headers or {},
            data=data,
            timeout=timeout,
        )
        if not raw:
            return None
        return json.loads(raw.decode("utf-8"))

    try:
        return _retry(
            operation,
            description=description,
            attempts=attempts if retry_safe else 1,
            backoff=backoff,
            sleep=sleep,
            retry_value_errors=retry_safe,
        )
    except ReleaseHTTPError:
        raise


def download_digest(
    url: str,
    *,
    headers: Mapping[str, str] | None = None,
    timeout: float = 30.0,
    attempts: int = 4,
    backoff: float = 0.5,
    sleep: Callable[[float], None] = time.sleep,
    chunk_size: int = 1024 * 1024,
) -> str:
    description = f"GET {display_url(url)}"
    return _retry(
        lambda: _download_digest_once(
            url,
            headers=headers or {},
            timeout=timeout,
            chunk_size=chunk_size,
        ),
        description=description,
        attempts=attempts,
        backoff=backoff,
        sleep=sleep,
    )
