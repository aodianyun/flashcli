"""Repository-local work roots that stay off the Windows system drive.

Test temp, Go build cache, uv cache and release snapshots stay on the
checkout drive instead of filling ``C:`` when the repository is on another
drive.  Test temp defaults next to the checkout (``<checkout>-test-tmp``) so
tests that walk up from a temporary directory do not see the repository;
build caches and release sessions live under the ignored ``dist/`` tree.
``FLASHCLI_TEST_TMP`` and ``FLASHCLI_RELEASE_CACHE`` explicitly override
these defaults.
"""

from __future__ import annotations

import json
import os
import uuid
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
WORKSPACE_ROOT_ENV = "FLASHCLI_WORKSPACE_ROOT"
SAVED_ENV_KEYS = (
    "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM",
    "FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT",
    "FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT",
)


def cache_root(root: Path | None = None) -> Path:
    return (root or ROOT).resolve() / "dist" / "cache"


def _workspace_root(root: Path | None) -> Path:
    raw = os.environ.get(WORKSPACE_ROOT_ENV, "").strip()
    if raw:
        path = Path(raw).expanduser()
        if path.is_absolute():
            return path.resolve()
    if root is not None:
        return root.resolve()
    return ROOT.resolve()


def temp_root(root: Path | None = None) -> Path:
    base = _workspace_root(root)
    raw = os.environ.get("FLASHCLI_TEST_TMP", "").strip()
    if raw:
        path = Path(raw).expanduser()
        if path.is_absolute():
            return path
        return base / path
    # Keep test temp on the checkout drive but outside the repository tree:
    # Go tests chdir to a temp dir and rely on not finding a parent checkout.
    return base.parent / f"{base.name}-test-tmp"


def release_cache_root(root: Path | None = None) -> Path:
    raw = os.environ.get("FLASHCLI_RELEASE_CACHE", "").strip()
    if raw:
        path = Path(raw).expanduser()
        if path.is_absolute():
            return path
        return (root or ROOT).resolve() / path
    return (root or ROOT).resolve() / "dist" / "release-cache"


def harness_config_path(root: Path | None = None) -> Path:
    return cache_root(_workspace_root(root)) / "test-harness.json"


def load_saved_env(root: Path | None = None) -> dict[str, str]:
    path = harness_config_path(root)
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    if not isinstance(payload, dict):
        return {}
    env = payload.get("env")
    if not isinstance(env, dict):
        return {}
    saved: dict[str, str] = {}
    for key in SAVED_ENV_KEYS:
        value = env.get(key)
        if isinstance(value, str) and value.strip():
            saved[key] = value.strip()
    return saved


def save_saved_env(values: dict[str, str], root: Path | None = None) -> Path:
    path = harness_config_path(root)
    merged = load_saved_env(root)
    for key in SAVED_ENV_KEYS:
        value = values.get(key)
        if isinstance(value, str) and value.strip():
            merged[key] = value.strip()
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".tmp-" + uuid.uuid4().hex)
    tmp.write_text(
        json.dumps({"schema": 1, "env": merged}, indent=2, sort_keys=True) + "\n",
        encoding="utf-8",
    )
    os.replace(tmp, path)
    return path


def apply_saved_env(env: dict[str, str], root: Path | None = None) -> None:
    """Load persisted harness settings without overriding explicit env values."""
    for key, value in load_saved_env(root).items():
        if not env.get(key, "").strip():
            env[key] = value


def apply_work_env(env: dict[str, str], root: Path | None = None) -> None:
    """Route temp and build caches to the checkout drive on Windows.

    TEMP/TMP are always redirected (Windows sets them to a system-drive path
    by default) unless ``FLASHCLI_TEST_TMP`` is set.  Explicitly configured
    caches are preserved.
    """
    base = (root or ROOT).resolve()
    cache = cache_root(base)
    tmp = temp_root(base)
    tmp.mkdir(parents=True, exist_ok=True)
    go_tmp = tmp / "go"
    go_tmp.mkdir(parents=True, exist_ok=True)
    env["TEMP"] = str(tmp)
    env["TMP"] = str(tmp)
    env.setdefault("GOTMPDIR", str(go_tmp))
    env.setdefault("GOCACHE", str(cache / "go-build"))
    env.setdefault("UV_CACHE_DIR", str(cache / "uv"))


__all__ = [
    "ROOT",
    "SAVED_ENV_KEYS",
    "WORKSPACE_ROOT_ENV",
    "apply_saved_env",
    "apply_work_env",
    "cache_root",
    "harness_config_path",
    "load_saved_env",
    "release_cache_root",
    "save_saved_env",
    "temp_root",
]
