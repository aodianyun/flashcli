"""Load and verify FlashRT runtime Python dependencies from manifest or FlashRT pyproject."""

from __future__ import annotations

import json
import os
import re
import warnings
from dataclasses import dataclass, field
from enum import Enum
from pathlib import Path
from typing import Any

from packaging.requirements import Requirement

_TORCH_NAMES = frozenset({"torch", "pytorch"})
_TORCH_CUDA_WHEEL_NAMES = frozenset({"torchaudio", "torchvision", "torchtext"})

# PyPI distribution name -> primary importlib module name (when they differ).
_IMPORT_NAMES: dict[str, str] = {
    "pillow": "PIL",
    "pyyaml": "yaml",
    "opencv-python": "cv2",
    "opencv-python-headless": "cv2",
    "opencv-contrib-python": "cv2",
    "dm-tree": "tree",
    "huggingface-hub": "huggingface_hub",
    "melband-roformer-infer": "mel_band_roformer",
    "scikit-learn": "sklearn",
    "msgpack-numpy": "msgpack_numpy",
    "gitpython": "git",
    "paddlepaddle": "paddle",
    "paddlepaddle-gpu": "paddle",
}

_PROBE_RESULT_PREFIX = "FLASHCLI_REQUIREMENT_PROBE:"


class RequirementProbeStatus(str, Enum):
    """Stable result of probing an installed pip requirement in a bundle venv."""

    SATISFIED = "satisfied"
    DISTRIBUTION_MISSING = "distribution_missing"
    VERSION_MISMATCH = "version_mismatch"
    PAYLOAD_INCOMPLETE = "payload_incomplete"
    PROBE_FAILED = "probe_failed"


@dataclass(frozen=True)
class RequirementProbeResult:
    """Typed result crossing the host-process to bundle-venv boundary."""

    status: RequirementProbeStatus
    version: str | None = None
    detail: str = ""

    @property
    def satisfied(self) -> bool:
        return self.status is RequirementProbeStatus.SATISFIED


# Imported by the generated venv probe. Wheels own their installed file list,
# including native libraries and data outside site-packages. Validate that
# layout for every distribution instead of inferring import roots from a PyPI
# name; actual runtime imports belong to inference code that uses the module.
_INSTALLED_PAYLOAD_PROBE = r'''
def _installed_payload_probe(dist):
    """Return ``(complete, detail)`` for the installed wheel RECORD."""
    import csv
    import io
    import sys
    from pathlib import Path

    record = dist.read_text("RECORD")
    if record is None:
        return False, "installed distribution has no RECORD"

    venv_root = Path(sys.prefix).resolve()
    for row in csv.reader(io.StringIO(record)):
        if not row or not row[0].strip():
            continue
        recorded_path = row[0].strip()
        parts = recorded_path.replace("\\", "/").split("/")
        if any(part.endswith(".dist-info") for part in parts):
            continue

        installed = Path(dist.locate_file(recorded_path)).resolve()
        try:
            installed.relative_to(venv_root)
        except ValueError:
            return (
                False,
                f"installed payload escapes the bundle venv: {recorded_path}",
            )

        expected_size = None
        if len(row) > 2 and row[2].strip():
            try:
                expected_size = int(row[2].strip())
            except ValueError:
                return (
                    False,
                    f"invalid RECORD size for installed payload: {recorded_path}",
                )
        if not installed.is_file():
            return False, f"installed payload file is missing: {recorded_path}"
        if expected_size is not None and installed.stat().st_size != expected_size:
            return (
                False,
                f"installed payload size does not match RECORD: {recorded_path}",
            )
    return True, ""
'''


@dataclass
class RuntimeRequirementsSpec:
    """Pip requirements for an installed runtime package."""

    pip_packages: list[str] = field(default_factory=list)
    torch_package: str = "torch"
    torch_index: str = ""
    optional_groups: dict[str, list[str]] = field(default_factory=dict)
    source: str = "unknown"

    def pip_packages_for_bundle(self) -> list[str]:
        """Inference-only pip packages declared by the bundle manifest."""
        return _dedupe_strings(list(self.pip_packages))

    def all_packages(self) -> list[str]:
        pkgs = list(self.pip_packages_for_bundle())
        if self.torch_package.strip():
            pkgs.insert(0, self.torch_package)
        return _dedupe_strings(pkgs)


def _load_toml(path: Path) -> dict:
    text = path.read_text(encoding="utf-8")
    try:
        import tomllib

        return tomllib.loads(text)
    except ImportError:
        import tomli

        return tomli.loads(text)


def _req_name(spec: str) -> str:
    return Requirement(spec).name.lower()


def requirement_package_name(spec: str) -> str:
    """Normalized PyPI distribution name for a pip requirement string."""
    return _req_name(spec)


def declared_package_names(spec: RuntimeRequirementsSpec) -> frozenset[str]:
    """Normalized distribution names declared by the manifest stack."""
    return frozenset(_req_name(pkg) for pkg in spec.all_packages())


def torch_ecosystem_package_names() -> frozenset[str]:
    """Distribution names that must come from the PyTorch CUDA wheel index."""
    return _TORCH_NAMES | _TORCH_CUDA_WHEEL_NAMES


def uses_torch_cuda_wheel_index(spec: str) -> bool:
    """True for packages that must install from the PyTorch CUDA wheel index."""
    return _req_name(spec) in _TORCH_CUDA_WHEEL_NAMES


def _dedupe_strings(items: list[str]) -> list[str]:
    seen: set[str] = set()
    out: list[str] = []
    for item in items:
        key = _req_name(item)
        if key in seen:
            continue
        seen.add(key)
        out.append(item)
    return out


def parse_torch_dependency(value: Any) -> tuple[str, str]:
    """Return ``(pip_package_spec, torch_index)`` from manifest ``python_dependencies.torch``."""
    if value is False or value is None:
        return "", ""
    if isinstance(value, dict):
        pkg = str(value.get("package", "torch")).strip() or "torch"
        idx = str(value.get("index", "")).strip()
        return pkg, idx
    if isinstance(value, str):
        s = value.strip()
        if s.lower() in ("", "skip", "none", "false"):
            return "", ""
        return s or "torch", ""
    s = str(value).strip()
    return (s, "") if s else ("torch", "")


def _torch_package_from_manifest(value: Any) -> str:
    """Return pip torch spec, or empty string to skip torch install (stub bundles)."""
    pkg, _ = parse_torch_dependency(value)
    return pkg


def _split_torch(packages: list[str]) -> tuple[str, list[str]]:
    torch_spec = "torch"
    non_torch: list[str] = []
    for spec in packages:
        if _req_name(spec) in _TORCH_NAMES:
            torch_spec = spec
        else:
            non_torch.append(spec)
    return torch_spec, non_torch


def _runtime_requirements_file(repo_root: Path) -> Path:
    return repo_root / "requirements" / "runtime-inference.txt"


def extract_from_flashrt_pyproject(repo_root: Path) -> RuntimeRequirementsSpec:
    """Read requirements/runtime-inference.txt + ``pyproject.toml`` torch extra."""
    merged: list[str] = []
    req_file = _runtime_requirements_file(repo_root)
    if req_file.is_file():
        merged.extend(_parse_requirements_txt(req_file.read_text(encoding="utf-8")))

    path = repo_root / "pyproject.toml"
    if path.is_file():
        data = _load_toml(path)
        project = data.get("project", {})
        optional = project.get("optional-dependencies", {})
        merged.extend(project.get("dependencies", []))
        merged.extend(optional.get("torch", []))
    elif not merged:
        raise FileNotFoundError(
            f"FlashRT dependencies not found: need {req_file} or {path}"
        )

    merged = _dedupe_strings(merged)

    torch_spec, pip_packages = _split_torch(merged)
    return RuntimeRequirementsSpec(
        pip_packages=pip_packages,
        torch_package=torch_spec,
        optional_groups={
            "server": list(optional.get("server", [])),
        },
        source=f"flashrt-pyproject:{path}",
    )


def _parse_requirements_txt(text: str) -> list[str]:
    lines: list[str] = []
    for raw in text.splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        lines.append(line)
    return lines


def _spec_from_python_dependencies(
    py: dict[str, Any],
    *,
    source: str,
    pip_from_txt: list[str] | None = None,
) -> RuntimeRequirementsSpec | None:
    pip = list(py.get("pip", []))
    if pip_from_txt:
        pip.extend(pip_from_txt)
    pip = _dedupe_strings(pip)
    torch_spec, torch_index = parse_torch_dependency(py.get("torch", "torch"))
    optional = py.get("optional_groups", {})
    if isinstance(optional, dict):
        groups = {str(k): list(v) for k, v in optional.items()}
    else:
        groups = {}
    # An explicit (possibly empty) python_dependencies block is authoritative.
    # In particular a runtime-less CPU bundle may intentionally declare no pip
    # packages and torch: false; do not fall back to host defaults.
    return RuntimeRequirementsSpec(
        pip_packages=pip,
        torch_package=torch_spec,
        torch_index=torch_index,
        optional_groups=groups,
        source=source,
    )


def load_from_bundle_root(bundle_root: Path) -> RuntimeRequirementsSpec:
    """Load ``python_dependencies`` from ``flashcli-bundle.json``."""
    bundle_root = bundle_root.resolve()
    bundle_json = bundle_root / "flashcli-bundle.json"
    if not bundle_json.is_file():
        raise FileNotFoundError(f"Missing {bundle_json}")

    data = json.loads(bundle_json.read_text(encoding="utf-8"))
    req_path = bundle_root / "requirements-runtime.txt"
    pip_from_txt: list[str] = []
    if req_path.is_file():
        pip_from_txt = _parse_requirements_txt(req_path.read_text(encoding="utf-8"))

    py = data.get("python_dependencies")
    if not isinstance(py, dict):
        # v4 keeps shared dependencies under defaults; an explicitly selected
        # environment may replace them.
        defaults = data.get("defaults")
        if isinstance(defaults, dict):
            py = defaults.get("python_dependencies")
        env_key = os.environ.get("FLASHCLI_RUNTIME_ENV_KEY", "").strip()
        environments = data.get("environments")
        if env_key and isinstance(environments, dict):
            block = environments.get(env_key)
            if isinstance(block, dict) and isinstance(block.get("python_dependencies"), dict):
                py = block["python_dependencies"]
    if isinstance(py, dict):
        spec = _spec_from_python_dependencies(
            py,
            source=f"flashcli-bundle.json:{bundle_json}",
            pip_from_txt=pip_from_txt,
        )
        if spec is not None:
            return spec

    if pip_from_txt:
        torch_spec, pip_packages = _split_torch(pip_from_txt)
        return RuntimeRequirementsSpec(
            pip_packages=pip_packages,
            torch_package=torch_spec,
            source=f"requirements-runtime.txt:{req_path}",
        )

    raise FileNotFoundError(
        f"No python_dependencies in {bundle_json} and no requirements-runtime.txt"
    )


def _flashcli_bundled_inference_spec() -> RuntimeRequirementsSpec:
    """Last-resort runtime deps shipped with flashcli (dev bundles without manifest)."""
    flashcli_root = Path(__file__).resolve().parents[3]
    req_file = flashcli_root / "scripts" / "requirements" / "runtime-inference.txt"
    pip_packages: list[str] = []
    if req_file.is_file():
        pip_packages = _parse_requirements_txt(req_file.read_text(encoding="utf-8"))
    if not pip_packages:
        pip_packages = [
            "numpy",
            "pyyaml",
            "safetensors",
            "sentencepiece",
            "ml_dtypes",
            "transformers<4.56",
            "pillow",
        ]
    return RuntimeRequirementsSpec(
        pip_packages=pip_packages,
        torch_package="torch",
        source=f"flashcli-bundled:{req_file}",
    )


def _flashrt_repo_candidates() -> list[Path]:
    flashcli_root = Path(__file__).resolve().parents[3]
    seen: set[Path] = set()
    candidates: list[Path] = []
    for raw in (
        os.environ.get("FLASHRT_REPO_ROOT", "").strip(),
        os.environ.get("FLASHRT_REPO", "").strip(),
    ):
        if not raw:
            continue
        path = Path(raw).expanduser().resolve()
        if path not in seen:
            seen.add(path)
            candidates.append(path)
    for path in (
        flashcli_root.parent / "FlashRT",
        flashcli_root.parent,
    ):
        resolved = path.resolve()
        if resolved not in seen:
            seen.add(resolved)
            candidates.append(resolved)
    return candidates


def resolve_runtime_requirements(
    runtime_dir: Path | None = None,
    *,
    bundle_root: Path | None = None,
) -> RuntimeRequirementsSpec:
    """Load deps from ``flashcli-bundle.json``, else FlashRT source tree fallback."""
    root = bundle_root or runtime_dir
    if root is not None and root.is_dir():
        try:
            return load_from_bundle_root(root)
        except FileNotFoundError:
            pass

    for candidate in _flashrt_repo_candidates():
        if (candidate / "pyproject.toml").is_file() and (candidate / "flash_rt").is_dir():
            try:
                spec = extract_from_flashrt_pyproject(candidate)
                spec.source = f"fallback-pyproject:{candidate}"
                return spec
            except (FileNotFoundError, KeyError, ValueError):
                continue

    return _flashcli_bundled_inference_spec()


def write_runtime_requirements_artifacts(
    stage_dir: Path,
    spec: RuntimeRequirementsSpec,
    *,
    merge_into_manifest: dict | None = None,
) -> None:
    """Write requirements-runtime.txt (author reference only).

    ``merge_into_manifest`` is deprecated: ``flashcli-bundle.json`` is publisher-owned;
    build must not overwrite ``python_dependencies``. See docs/bundle_publish_standard.md §3.0.
    """
    stage_dir = stage_dir.resolve()
    lines = spec.pip_packages_for_bundle()
    (stage_dir / "requirements-runtime.txt").write_text(
        "\n".join(lines) + ("\n" if lines else ""),
        encoding="utf-8",
    )
    if merge_into_manifest is not None:
        warnings.warn(
            "merge_into_manifest is deprecated; maintain python_dependencies in "
            "flashcli-bundle.json instead (see docs/bundle_publish_standard.md §3.0)",
            DeprecationWarning,
            stacklevel=2,
        )
        merge_into_manifest["python_dependencies"] = {
            "torch": spec.torch_package,
            "pip": spec.pip_packages,
        }


def import_names_for_requirement(spec: str) -> list[str]:
    """Candidate import roots for a pip spec (mapping, then PyPI-name heuristic)."""
    name = _req_name(spec)
    candidates: list[str] = []
    mapped = _IMPORT_NAMES.get(name)
    if mapped:
        candidates.append(mapped)
    heuristic = re.sub(r"[-.]", "_", name)
    if heuristic not in candidates:
        candidates.append(heuristic)
    return candidates


def import_name_for_requirement(spec: str) -> str:
    return import_names_for_requirement(spec)[0]


def pythonpath_env(bundle_root: Path | None) -> dict[str, str]:
    env = os.environ.copy()
    if bundle_root is None:
        return env
    root = str(bundle_root.expanduser().resolve())
    prev = env.get("PYTHONPATH", "")
    env["PYTHONPATH"] = root + (os.pathsep + prev if prev else "")
    return env


def _import_probe_env() -> dict[str, str]:
    """Env for pip-package import probes: never inherit host PYTHONPATH/PYTHONHOME."""
    env = os.environ.copy()
    env.pop("PYTHONPATH", None)
    env.pop("PYTHONHOME", None)
    return env


def _probe_python_argv(python: Path | str) -> list[str]:
    """Python argv prefix for bundle-venv probes (isolated from host PYTHONPATH)."""
    return [str(python), "-I"]


_PURELIB_CACHE: dict[str, Path] = {}


def venv_purelib(python: Path | str) -> Path | None:
    """Return the bundle venv ``site-packages`` directory (``sysconfig``-accurate).

    A found directory is cached per interpreter path for the life of the
    process: activation asks for it many times and each probe is a Python
    subprocess. A miss is not cached, so a venv created later is still found.
    """
    key = str(python)
    cached = _PURELIB_CACHE.get(key)
    if cached is not None and cached.is_dir():
        return cached
    import subprocess

    proc = subprocess.run(
        _probe_python_argv(python)
        + [
            "-c",
            "import json, sysconfig; print(json.dumps(sysconfig.get_path('purelib')))",
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        return None
    try:
        site = Path(json.loads(proc.stdout))
    except (TypeError, ValueError):
        return None
    if not site.is_dir():
        return None
    _PURELIB_CACHE[key] = site
    return site


def _requirement_probe_script(spec: str) -> str:
    """Subprocess script: venv distribution metadata + installed wheel payload.

    The installed ``RECORD`` is the wheel's file ownership contract for Python
    modules, native libraries, and data alike. Normal probe outcomes are emitted
    as one prefixed JSON record on stdout; process failures are left for the
    parent to classify.
    Version specifier checks run in the parent (needs ``packaging`` on host only).
    """
    req = Requirement(spec)

    return f"""
import importlib.metadata as md
import json
import sys
import sysconfig
from pathlib import Path

{_INSTALLED_PAYLOAD_PROBE}

dist_name = {req.name!r}


def emit(status, **fields):
    payload = {{"status": status}}
    payload.update(fields)
    print({_PROBE_RESULT_PREFIX!r} + json.dumps(payload, sort_keys=True))


purelib = Path(sysconfig.get_path("purelib")).resolve()

try:
    dist = md.distribution(dist_name)
    anchor = Path(dist.locate_file("")).resolve()
    anchor.relative_to(purelib)
except (md.PackageNotFoundError, ValueError, TypeError) as exc:
    emit("distribution_missing", detail=str(exc))
    raise SystemExit(0)

payload_complete, payload_detail = _installed_payload_probe(dist)
if payload_complete:
    emit("satisfied", version=dist.version)
else:
    emit("payload_incomplete", version=dist.version, detail=payload_detail)
"""


def _run_requirement_probe(
    spec: str,
    *,
    python: Path | str,
) -> RequirementProbeResult:
    import subprocess

    req = Requirement(spec)
    proc = subprocess.run(
        _probe_python_argv(python) + ["-c", _requirement_probe_script(spec)],
        env=_import_probe_env(),
        capture_output=True,
        text=True,
        check=False,
    )
    payload: dict[str, Any] | None = None
    for line in reversed(proc.stdout.splitlines()):
        if not line.startswith(_PROBE_RESULT_PREFIX):
            continue
        try:
            decoded = json.loads(line.removeprefix(_PROBE_RESULT_PREFIX))
        except json.JSONDecodeError:
            continue
        if isinstance(decoded, dict):
            payload = decoded
            break
    output = "\n".join(
        part.strip() for part in (proc.stdout, proc.stderr) if part.strip()
    )
    if proc.returncode != 0:
        return RequirementProbeResult(
            RequirementProbeStatus.PROBE_FAILED,
            detail=f"probe exited {proc.returncode}: {output[-2000:]}",
        )
    if payload is None:
        return RequirementProbeResult(
            RequirementProbeStatus.PROBE_FAILED,
            detail=f"probe returned no structured result: {output[-2000:]}",
        )
    try:
        status = RequirementProbeStatus(str(payload["status"]))
    except (KeyError, ValueError):
        return RequirementProbeResult(
            RequirementProbeStatus.PROBE_FAILED,
            detail=f"probe returned an invalid status: {payload!r}",
        )
    raw_version = payload.get("version")
    version = str(raw_version) if raw_version is not None else None
    detail = str(payload.get("detail", ""))
    if status is RequirementProbeStatus.SATISFIED:
        if not version:
            return RequirementProbeResult(
                RequirementProbeStatus.PROBE_FAILED,
                detail="probe reported success without an installed version",
            )
        if req.specifier and version not in req.specifier:
            return RequirementProbeResult(
                RequirementProbeStatus.VERSION_MISMATCH,
                version=version,
            )
    return RequirementProbeResult(
        status,
        version=version,
        detail=detail,
    )


def probe_requirement(
    spec: str,
    *,
    python: Path | str,
    bundle_root: Path | None = None,
) -> RequirementProbeResult:
    """Probe one pip requirement in the target bundle venv.

    The typed result is the single contract used by install decisions and
    diagnostics. ``bundle_root`` remains accepted for API compatibility and
    never modifies the isolated interpreter environment.
    """
    del bundle_root
    return _run_requirement_probe(spec, python=python)


def requirement_installed(
    spec: str,
    *,
    python: Path | str,
    bundle_root: Path | None = None,
) -> bool:
    """True when ``spec`` is completely installed in the target bundle venv.

    This verifies the installed distribution rather than requiring every pip
    distribution to be a Python import package. Every file outside the
    distribution metadata that is listed in the installed ``RECORD`` must
    exist inside the venv and match its recorded size. Probes run with
    ``python -I`` and never inherit host ``PYTHONPATH``. Runtime imports are
    intentionally outside this contract.
    """
    return probe_requirement(spec, python=python, bundle_root=bundle_root).satisfied


def requirement_import_satisfied(
    spec: str,
    *,
    python: Path | str,
    bundle_root: Path | None = None,
) -> bool:
    """Compatibility name for :func:`requirement_installed`."""
    return requirement_installed(spec, python=python, bundle_root=bundle_root)


def requirement_failure_reason(
    spec: str,
    *,
    python: Path | str,
    bundle_root: Path | None = None,
) -> str | None:
    """Explain why :func:`requirement_installed` is false."""
    req = Requirement(spec)
    result = probe_requirement(spec, python=python, bundle_root=bundle_root)
    if result.satisfied:
        return None
    if result.status is RequirementProbeStatus.DISTRIBUTION_MISSING:
        return f"distribution {req.name!r} not installed in bundle venv"
    if result.status is RequirementProbeStatus.VERSION_MISMATCH:
        return f"installed version does not satisfy {req.specifier!r}"
    if result.status is RequirementProbeStatus.PAYLOAD_INCOMPLETE:
        return f"installed distribution payload is incomplete: {result.detail}"
    if result.detail:
        return f"requirement probe failed: {result.detail}"
    return "requirement probe failed"


def requirement_import_failure_reason(
    spec: str,
    *,
    python: Path | str,
    bundle_root: Path | None = None,
) -> str | None:
    """Compatibility name for :func:`requirement_failure_reason`."""
    return requirement_failure_reason(spec, python=python, bundle_root=bundle_root)


def requirement_needs_pip_install(
    spec: str,
    *,
    python: Path | str,
    bundle_root: Path | None = None,
    force: bool = False,
) -> bool:
    if force:
        return True
    return not requirement_installed(spec, python=python, bundle_root=bundle_root)
