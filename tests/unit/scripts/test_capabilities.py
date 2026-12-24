"""Capability probes must be bounded, versioned, and explicit about failures."""

from __future__ import annotations

import os
import time
from types import SimpleNamespace

import pytest

from support import capabilities


def _proc(returncode: int = 0, stdout: str = "") -> SimpleNamespace:
    return SimpleNamespace(returncode=returncode, stdout=stdout, stderr="")


def test_go_requires_the_1_24_toolchain(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(capabilities, "_go_binary", lambda: "/usr/local/go/bin/go")
    monkeypatch.setattr(capabilities, "_run", lambda *a, **k: _proc(stdout="go version go1.24.3 linux/amd64"))
    ok, detail = capabilities._check_requirement("go")
    assert ok and "1.24.3" in detail

    monkeypatch.setattr(capabilities, "_run", lambda *a, **k: _proc(stdout="go version go1.22.9 linux/amd64"))
    ok, detail = capabilities._check_requirement("go")
    assert not ok and "go 1.22.9" in detail

    monkeypatch.setattr(capabilities, "_go_binary", lambda: None)
    ok, detail = capabilities._check_requirement("go")
    assert not ok and "GO=" in detail


def test_git_bash_rejects_wsl_stub_and_needs_msys(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(capabilities.platform, "system", lambda: "Windows")
    monkeypatch.setattr(capabilities, "resolve_bash", lambda env=None: "C:/Git/bin/bash.exe")
    monkeypatch.setattr(
        capabilities,
        "_run",
        lambda *a, **k: _proc(stdout="GNU bash, version 5.2 (x86_64-pc-msys)"),
    )
    ok, detail = capabilities._check_requirement("git_bash")
    assert ok and "Git for Windows Bash" in detail

    monkeypatch.setattr(
        capabilities,
        "_run",
        lambda *a, **k: _proc(stdout="GNU bash, version 5.2 (x86_64-pc-linux-gnu)"),
    )
    ok, detail = capabilities._check_requirement("git_bash")
    assert not ok and "WindowsApps" in detail


def test_python_index_uses_the_configured_mirror(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("PIP_INDEX_URL", "https://mirror.example/simple/")
    monkeypatch.delenv("UV_INDEX_URL", raising=False)
    monkeypatch.delenv("UV_DEFAULT_INDEX", raising=False)
    assert capabilities.python_index_url() == "https://mirror.example/simple/"

    seen: list[str] = []

    def reachable(url: str, timeout: float = 0) -> tuple[bool, str]:
        seen.append(url)
        return True, "HTTP 200"

    monkeypatch.setattr(capabilities, "_probe_url", reachable)
    ok, detail = capabilities._check_requirement("python_index")
    assert ok and "mirror.example" in detail and seen == ["https://mirror.example/simple/"]

    monkeypatch.setattr(capabilities, "_probe_url", lambda url, timeout=0: (False, "timed out"))
    ok, detail = capabilities._check_requirement("python_index")
    assert not ok and "UV_INDEX_URL/PIP_INDEX_URL" in detail


def test_python_index_defaults_to_pypi(tmp_path, monkeypatch: pytest.MonkeyPatch) -> None:
    for key in ("PIP_INDEX_URL", "UV_INDEX_URL", "UV_DEFAULT_INDEX"):
        monkeypatch.delenv(key, raising=False)
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.delenv("USERPROFILE", raising=False)
    assert capabilities.python_index_url() == capabilities.DEFAULT_PYPI_INDEX


def test_network_preflight_probes_live_endpoints(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[str] = []

    def reachable(url: str, timeout: float = 0) -> tuple[bool, str]:
        seen.append(url)
        return True, "HTTP 200"

    monkeypatch.setattr(capabilities, "_probe_url", reachable)
    ok, detail = capabilities._check_requirement("network")
    assert ok and len(seen) == 5 and "hf-mirror" in detail and "ModelScope" in detail
    assert any("flashhub-api.aodianyun.com" in url for url in seen)
    assert any("gitee.com" in url for url in seen)
    assert any("github.com" in url for url in seen)

    def hf_down(url: str, timeout: float = 0) -> tuple[bool, str]:
        if "hf-mirror" in url:
            return False, "HTTP 503"
        return True, "HTTP 200"

    monkeypatch.setattr(capabilities, "_probe_url", hf_down)
    ok, detail = capabilities._check_requirement("network")
    assert not ok and "hf-mirror" in detail and "503" in detail


def test_desktop_env_auto_mode_checks_disposable_base(monkeypatch: pytest.MonkeyPatch) -> None:
    for key in (
        "FLASHCLI_DESKTOP_API_URL",
        "FLASHCLI_DESKTOP_MODELS",
        "FLASHCLI_DESKTOP_MULTI",
        "FLASHCLI_DESKTOP_WSL_DISTRO",
        "FLASHCLI_TEST_WSL_DISTRO",
        "FLASHCLI_DESKTOP_BASE_HOME",
        "FLASHCLI_ALLOW_HOST_DESKTOP",
    ):
        monkeypatch.delenv(key, raising=False)
    monkeypatch.setattr(
        capabilities.shutil,
        "which",
        lambda name: "wsl.exe" if name in {"wsl", "wsl.exe"} else None,
    )
    calls: list[list[str]] = []

    class Result:
        def __init__(self, returncode: int) -> None:
            self.returncode = returncode
            self.stdout = ""
            self.stderr = ""

    def fake_run(cmd, **_kwargs):
        calls.append(list(cmd))
        return Result(1)

    monkeypatch.setattr(capabilities.subprocess, "run", fake_run)
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "base home not found" in detail
    assert calls and calls[0][:6] == [
        "wsl.exe",
        "-d",
        "flashserver_test_ubuntu24",
        "-u",
        "root",
        "--",
    ]

    monkeypatch.setattr(capabilities.subprocess, "run", lambda cmd, **_kw: Result(0))
    ok, detail = capabilities._check_requirement("desktop_env")
    assert ok and "auto disposable WSL daemon" in detail
    assert "desktop-acceptance-base" in detail

    monkeypatch.setenv("FLASHCLI_DESKTOP_WSL_DISTRO", "flashserver_ubuntu")
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "not a disposable test distro" in detail

    monkeypatch.setenv("FLASHCLI_DESKTOP_WSL_DISTRO", "flashserver_test_ubuntu24")
    monkeypatch.setenv("FLASHCLI_DESKTOP_BASE_HOME", "relative/base")
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "absolute WSL path" in detail


def test_desktop_env_requires_models_and_a_ready_api(monkeypatch: pytest.MonkeyPatch) -> None:
    for key in (
        "FLASHCLI_DESKTOP_API_URL",
        "FLASHCLI_DESKTOP_MODELS",
        "FLASHCLI_DESKTOP_MULTI",
        "FLASHCLI_DESKTOP_WSL_DISTRO",
        "FLASHCLI_DESKTOP_WSL_HOME",
        "FLASHCLI_ALLOW_HOST_DESKTOP",
        "LOCALAPPDATA",
    ):
        monkeypatch.delenv(key, raising=False)
    monkeypatch.setenv("FLASHCLI_DESKTOP_API_URL", "http://127.0.0.1:8790")
    monkeypatch.setenv("FLASHCLI_DESKTOP_MODELS", "ns/a,ns/b")
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "needs 3 model ids" in detail

    monkeypatch.setenv("FLASHCLI_DESKTOP_MULTI", "0")
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "FLASHCLI_DESKTOP_WSL_DISTRO" in detail
    monkeypatch.setenv("FLASHCLI_DESKTOP_WSL_DISTRO", "flashserver_test_ubuntu24")
    monkeypatch.setenv("FLASHCLI_DESKTOP_WSL_HOME", "/root/.flashcli-desktop-test")
    monkeypatch.setattr(capabilities, "_probe_desktop_health", lambda api: (True, api + "/health"))
    ok, detail = capabilities._check_requirement("desktop_env")
    assert ok and "2 model id(s)" in detail and "flashserver_test_ubuntu24" in detail

    monkeypatch.setenv("FLASHCLI_DESKTOP_WSL_DISTRO", "flashserver_ubuntu")
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "not a disposable test distro" in detail
    monkeypatch.setenv("FLASHCLI_DESKTOP_WSL_DISTRO", "flashserver_test_ubuntu24")

    monkeypatch.setattr(
        capabilities, "_probe_desktop_health", lambda api: (False, "connection refused")
    )
    ok, detail = capabilities._check_requirement("desktop_env")
    assert not ok and "desktop API not ready" in detail


def test_python_index_reads_the_install_mirror_file(
    tmp_path, monkeypatch: pytest.MonkeyPatch
) -> None:
    for key in ("PIP_INDEX_URL", "UV_INDEX_URL", "UV_DEFAULT_INDEX"):
        monkeypatch.delenv(key, raising=False)
    mirror = tmp_path / ".flashcli"
    mirror.mkdir()
    (mirror / "mirror.env").write_text(
        "FLASHCLI_USE_MIRROR=1\nPIP_INDEX_URL=https://mirror.example/simple/\n",
        encoding="utf-8",
    )
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.delenv("USERPROFILE", raising=False)
    assert capabilities.python_index_url() == "https://mirror.example/simple/"

    monkeypatch.setenv("UV_DEFAULT_INDEX", "https://uv.example/simple/")
    assert capabilities.python_index_url() == "https://uv.example/simple/"


def test_windows_probes_find_system_nvidia_smi_and_py312(
    tmp_path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(capabilities.platform, "system", lambda: "Windows")
    monkeypatch.setattr(capabilities.shutil, "which", lambda name: None)
    monkeypatch.setenv("SystemRoot", str(tmp_path))
    smi = tmp_path / "System32" / "nvidia-smi.exe"
    smi.parent.mkdir(parents=True)
    smi.write_bytes(b"MZ")
    assert capabilities._nvidia_smi() == str(smi)

    py312 = tmp_path / "python.exe"
    py312.write_bytes(b"MZ")
    monkeypatch.setattr(capabilities.shutil, "which", lambda name: "py" if name == "py" else None)

    def fake_run(cmd, timeout=0):
        if cmd[0] == "py":
            return _proc(stdout=str(py312))
        return _proc(returncode=0)

    monkeypatch.setattr(capabilities, "_run", fake_run)
    assert capabilities._python312_binary() == str(py312)


def test_test_extras_requires_pytest_and_timeout_plugin(monkeypatch: pytest.MonkeyPatch) -> None:
    present = set(capabilities._REQUIRED_MODULES["test_extras"]) - {"pytest_timeout"}
    monkeypatch.setattr(
        capabilities.importlib.util,
        "find_spec",
        lambda name: object() if name in present else None,
    )
    ok, detail = capabilities._check_requirement("test_extras")
    assert not ok and "pytest_timeout" in detail

    present.add("pytest_timeout")
    monkeypatch.setattr(
        capabilities.importlib.util,
        "find_spec",
        lambda name: object() if name in present else None,
    )
    ok, _detail = capabilities._check_requirement("test_extras")
    assert ok


def test_unknown_capability_is_a_hard_failure() -> None:
    ok, detail = capabilities._check_requirement("no-such-tool")
    assert not ok and "unknown capability" in detail


def test_inno_capability_handles_timeout_and_bounds_error(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(capabilities.shutil, "which", lambda name: "powershell.exe" if name == "powershell.exe" else None)

    def timeout(*args, **kwargs):
        raise capabilities.subprocess.TimeoutExpired(args[0], kwargs["timeout"])

    monkeypatch.setattr(capabilities.subprocess, "run", timeout)
    ok, detail = capabilities._check_requirement("inno_setup")
    assert not ok and "timed out after 15s" in detail

    error = "Inno Setup 6.2.1 at C:\\Tools\\ISCC.exe requires 6.6.0 " + "details " * 200
    monkeypatch.setattr(
        capabilities.subprocess, "run",
        lambda *args, **kwargs: SimpleNamespace(returncode=1, stdout="", stderr=error + "\nAt line 1: stack trace"),
    )
    ok, detail = capabilities._check_requirement("inno_setup")
    assert not ok and "6.2.1" in detail and "C:\\Tools\\ISCC.exe" in detail
    assert len(detail) < 350 and "stack trace" not in detail


def test_evaluate_requirements_reports_time_and_never_raises(monkeypatch: pytest.MonkeyPatch) -> None:
    def explode(req: str):
        raise RuntimeError("probe crashed")

    monkeypatch.setattr(capabilities, "_check_requirement", explode)
    results = capabilities.evaluate_requirements(["python"])
    assert results[0]["requirement"] == "python"
    assert results[0]["ok"] is False
    assert "probe crashed" in results[0]["detail"]
    assert results[0]["seconds"] >= 0


def test_dev_bin_names_follow_host() -> None:
    assert capabilities.dev_bin_names("Linux") == (
        "flashcli-linux-amd64",
        "flashserver-linux-amd64",
    )
    assert capabilities.dev_bin_names("Windows") == (
        "flashcli-windows-amd64.exe",
        "flashserver-windows-amd64.exe",
    )


def test_stale_dev_bins_are_detected(tmp_path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(capabilities.platform, "system", lambda: "Linux")
    go = tmp_path / "go" / "cmd" / "x"
    go.mkdir(parents=True)
    source = go / "main.go"
    source.write_text("package main\n", encoding="utf-8")
    bins = tmp_path / "dist" / "go"
    bins.mkdir(parents=True)
    for name in ("flashcli-linux-amd64", "flashserver-linux-amd64"):
        (bins / name).write_bytes(b"bin")

    now = time.time()
    os.utime(bins / "flashcli-linux-amd64", (now, now))
    os.utime(bins / "flashserver-linux-amd64", (now, now))
    os.utime(source, (now - 100, now - 100))
    assert capabilities.stale_dev_bins(tmp_path) == []

    os.utime(source, (now + 100, now + 100))
    assert capabilities.stale_dev_bins(tmp_path) == [
        "dist/go/flashcli-linux-amd64",
        "dist/go/flashserver-linux-amd64",
    ]
