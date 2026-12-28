"""Location and activation of the dedicated local test virtual environment."""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
TEST_EXTRAS_MODULES = (
    "flashcli_bundle",
    "pytest",
    "pytest_timeout",
    "fastapi",
    "uvicorn",
    "httpx",
    "httpx2",
    "websockets",
    "multipart",
    "uv",
)
TEST_EXTRAS_MINIMUM_VERSIONS = {"uv": "0.14.0"}

_MODULE_PROBE_MARKER = "FLASHCLI_TEST_ENV_PROBE:"


def _version_at_least(installed: str, minimum: str) -> bool:
    def parts(raw: str) -> tuple[int, int, int] | None:
        match = re.match(r"\s*(\d+)\.(\d+)(?:\.(\d+))?", raw)
        if not match:
            return None
        return tuple(int(part or 0) for part in match.groups())  # type: ignore[return-value]

    installed_parts = parts(installed)
    minimum_parts = parts(minimum)
    return bool(installed_parts and minimum_parts and installed_parts >= minimum_parts)


@dataclass(frozen=True)
class TestEnvironmentProbe:
    """Observed health of one Python interpreter for repository tests."""

    interpreter_ok: bool
    import_errors: tuple[tuple[str, str], ...] = ()
    pytest_runtime_error: str = ""
    source_ok: bool | None = None
    imported_source: str = ""
    version_errors: tuple[tuple[str, str], ...] = ()

    @property
    def ok(self) -> bool:
        return (
            self.interpreter_ok
            and not self.import_errors
            and not self.pytest_runtime_error
            and not self.version_errors
            and self.source_ok is not False
        )

    @property
    def missing(self) -> list[str]:
        modules = [name for name, _reason in self.import_errors]
        if not self.interpreter_ok:
            return ["python-interpreter", *modules]
        if self.pytest_runtime_error and "pytest" not in modules:
            modules.append("pytest-runtime")
        modules.extend(name for name, _reason in self.version_errors if name not in modules)
        return modules

    @property
    def detail(self) -> str:
        if not self.interpreter_ok:
            reasons = "; ".join(reason for _name, reason in self.import_errors)
            return reasons or "interpreter failed to start"
        parts = [f"{name}: {reason}" for name, reason in self.import_errors]
        if self.pytest_runtime_error:
            parts.append(f"pytest runtime: {self.pytest_runtime_error}")
        parts.extend(f"{name}: {reason}" for name, reason in self.version_errors)
        if self.source_ok is False:
            parts.append(
                "flashcli_bundle imported from "
                f"{self.imported_source or 'unknown source'}; expected editable source"
            )
        return "; ".join(parts)


def environment_root() -> Path:
    raw = os.environ.get("FLASHCLI_TEST_ENV", "").strip()
    path = Path(raw).expanduser() if raw else ROOT / "dist" / "test-env"
    return path if path.is_absolute() else ROOT / path


def environment_python(root: Path | None = None) -> Path:
    env = root or environment_root()
    if os.name == "nt":
        return env / "Scripts" / "python.exe"
    return env / "bin" / "python"


def probe_python_environment(
    executable: Path,
    modules: tuple[str, ...] = TEST_EXTRAS_MODULES,
    *,
    repository_root: Path | None = ROOT,
    timeout: float = 60,
    minimum_versions: dict[str, str] | None = None,
) -> TestEnvironmentProbe:
    """Import required modules and execute the test runner in one interpreter.

    Importing compiles source modules, so truncated or NUL-filled installed
    files fail closed. Repository checks also require ``flashcli_bundle`` to
    resolve from this checkout rather than a stale editable path. Installed
    distribution versions required by the repository test extra are checked
    through package metadata, so version drift is a real environment failure.
    """
    if not executable.is_file():
        return TestEnvironmentProbe(
            False, (("python-interpreter", f"missing executable {executable}"),)
        )
    if minimum_versions is None:
        required_versions = {
            name: version
            for name, version in TEST_EXTRAS_MINIMUM_VERSIONS.items()
            if name in modules
        }
    else:
        required_versions = dict(minimum_versions)
    expected_source = (
        str((repository_root / "flashcli-bundle" / "src").resolve())
        if repository_root is not None and "flashcli_bundle" in modules
        else ""
    )
    archived_source = (
        expected_source
        if repository_root is not None
        and (repository_root / ".flashcli-materialized-source.json").is_file()
        and os.path.normcase(os.path.abspath(executable))
        == os.path.normcase(os.path.abspath(sys.executable))
        else ""
    )
    query = """
import importlib
import json
from importlib import metadata
from pathlib import Path
import sys

errors = {}
imported_source = ""
versions = {}
if sys.argv[3]:
    sys.path.insert(0, sys.argv[3])
for name in json.loads(sys.argv[1]):
    try:
        module = importlib.import_module(name)
    except BaseException as exc:
        errors[name] = f"{type(exc).__name__}: {exc}"
    else:
        if name == "flashcli_bundle" and getattr(module, "__file__", None):
            imported_source = str(Path(module.__file__).resolve())
for distribution in json.loads(sys.argv[4]):
    try:
        versions[distribution] = metadata.version(distribution)
    except BaseException:
        versions[distribution] = ""
print(sys.argv[2] + json.dumps({
    "errors": errors,
    "imported_source": imported_source,
    "versions": versions,
}, sort_keys=True))
"""
    try:
        with tempfile.TemporaryDirectory(prefix="flashcli-env-probe-") as bytecode:
            proc = subprocess.run(
                [
                    str(executable),
                    "-I",
                    "-B",
                    "-X",
                    f"pycache_prefix={bytecode}",
                    "-c",
                    query,
                    json.dumps(list(modules)),
                    _MODULE_PROBE_MARKER,
                    archived_source,
                    json.dumps(sorted(required_versions)),
                ],
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                timeout=timeout,
            )
    except (OSError, subprocess.SubprocessError):
        return TestEnvironmentProbe(
            False, (("python-interpreter", "interpreter probe failed or timed out"),)
        )
    if proc.returncode != 0:
        output = (proc.stderr or proc.stdout or "interpreter exited non-zero").strip()
        return TestEnvironmentProbe(
            False,
            (("python-interpreter", output.splitlines()[-1][:500]),),
        )
    payload = None
    marker = _MODULE_PROBE_MARKER
    for line in reversed(proc.stdout.splitlines()):
        if not line.startswith(marker):
            continue
        try:
            candidate = json.loads(line.removeprefix(marker))
        except ValueError:
            continue
        if isinstance(candidate, dict):
            payload = candidate
            break
    if payload is None:
        return TestEnvironmentProbe(
            False, (("python-interpreter", "module probe returned no result"),)
        )
    raw_errors = payload.get("errors")
    errors = (
        tuple((str(name), str(reason)) for name, reason in raw_errors.items())
        if isinstance(raw_errors, dict)
        else (("python-interpreter", "module probe returned invalid errors"),)
    )
    imported_source = str(payload.get("imported_source", ""))
    source_ok: bool | None = None
    if expected_source and imported_source:
        try:
            Path(imported_source).resolve().relative_to(Path(expected_source))
        except ValueError:
            source_ok = False
        else:
            source_ok = True
    elif expected_source and "flashcli_bundle" not in dict(errors):
        source_ok = False
    raw_versions = payload.get("versions")
    versions = raw_versions if isinstance(raw_versions, dict) else {}
    version_errors: list[tuple[str, str]] = []
    for distribution, minimum in sorted(required_versions.items()):
        installed = str(versions.get(distribution, "") or "")
        if not installed:
            version_errors.append(
                (
                    distribution,
                    f"installed version unavailable; required >={minimum}",
                )
            )
        elif not _version_at_least(installed, minimum):
            version_errors.append(
                (
                    distribution,
                    f"installed {installed} is older than required {minimum}",
                )
            )

    pytest_runtime_error = ""
    if "pytest" in modules and "pytest" not in dict(errors):
        try:
            with tempfile.TemporaryDirectory(prefix="flashcli-env-pytest-") as bytecode:
                runtime = subprocess.run(
                    [
                        str(executable),
                        "-I",
                        "-B",
                        "-X",
                        f"pycache_prefix={bytecode}",
                        "-m",
                        "pytest",
                        "--version",
                    ],
                    capture_output=True,
                    text=True,
                    encoding="utf-8",
                    errors="replace",
                    timeout=timeout,
                )
        except (OSError, subprocess.SubprocessError) as exc:
            pytest_runtime_error = str(exc)
        else:
            if runtime.returncode != 0:
                output = (runtime.stderr or runtime.stdout or "pytest exited non-zero").strip()
                pytest_runtime_error = output.splitlines()[-1][:500]
    return TestEnvironmentProbe(
        True,
        errors,
        pytest_runtime_error,
        source_ok,
        imported_source,
        tuple(version_errors),
    )


def missing_modules(
    root: Path | None = None, modules: tuple[str, ...] = TEST_EXTRAS_MODULES
) -> list[str]:
    """Return required modules failing to load in the dedicated environment."""
    executable = environment_python(root)
    return probe_python_environment(executable, modules).missing


def _interpreter_usable(executable: Path, timeout: float = 15) -> bool:
    try:
        proc = subprocess.run(
            [str(executable), "-I", "-B", "-c", "pass"],
            capture_output=True,
            timeout=timeout,
        )
    except (OSError, subprocess.SubprocessError):
        return False
    return proc.returncode == 0


def activate_if_prepared(*, required: bool = False) -> None:
    """Re-exec into the prepared test environment when one is available.

    Execution never creates or repairs this environment. Required entry points
    fail with preparation guidance when it is missing or its interpreter is
    unusable; optional callers keep their current interpreter.
    """
    root = environment_root()
    executable = environment_python(root)
    if not executable.is_file():
        if required:
            raise RuntimeError(
                f"dedicated test environment is missing: {root}; run "
                "python scripts/test_env_prepare.py PROFILE"
            )
        return
    activated = os.environ.copy()
    bin_dir = str(executable.parent)
    path = activated.get("PATH", "")
    activated["PATH"] = bin_dir + (os.pathsep + path if path else "")
    activated["VIRTUAL_ENV"] = str(root)
    activated["FLASHCLI_PYTHON"] = str(executable)
    activated["FLASHCLI_SETUP_PYTHON"] = str(executable)
    if Path(sys.prefix).resolve() == root.resolve():
        os.environ["PATH"] = activated["PATH"]
        os.environ["VIRTUAL_ENV"] = activated["VIRTUAL_ENV"]
        os.environ["FLASHCLI_PYTHON"] = activated["FLASHCLI_PYTHON"]
        os.environ["FLASHCLI_SETUP_PYTHON"] = activated["FLASHCLI_SETUP_PYTHON"]
        return
    if not _interpreter_usable(executable):
        message = (
            f"dedicated test environment interpreter is unhealthy: {root}; "
            "run `python scripts/test_env_prepare.py PROFILE --recreate` "
            "to rebuild it explicitly"
        )
        if required:
            raise RuntimeError(message)
        return
    if os.name == "nt":
        # Windows execv overlays by spawning without inheriting Python's
        # captured handles, which drops output and makes callers return early.
        raise SystemExit(subprocess.call([str(executable), *sys.argv], env=activated))
    os.execve(str(executable), [str(executable), *sys.argv], activated)
