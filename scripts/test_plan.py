#!/usr/bin/env python3
"""Profile resolution and command construction without process execution."""

from __future__ import annotations

import platform
import sys
from dataclasses import dataclass, field
from pathlib import Path

from test_errors import ProfileError

ROOT = Path(__file__).resolve().parents[1]


@dataclass
class Step:
    """One executable unit of a profile.

    `timeout_s` is a hard kill limit; `expected_s` is the review budget that
    prints a WARN without failing. `outputs` are repository-relative artifacts
    that must exist before a resumed step is trusted.
    """

    name: str
    argv: list[str]
    timeout_s: float | None = None
    expected_s: float | None = None
    outputs: list[str] = field(default_factory=list)
    extra: dict = field(default_factory=dict)
    stream: bool = True
    cwd: str | None = None
    save_output: str | None = None
    reusable: bool = True
def host_arch() -> str:
    raw = platform.machine().lower()
    if raw in {"x86_64", "amd64"}:
        return "amd64"
    if raw in {"aarch64", "arm64"}:
        return "arm64"
    return raw
def host_os() -> str:
    return platform.system().lower()
def profile_has_variant(name: str, data: dict, os_name: str) -> bool:
    raw = data["profiles"].get(name, {})
    return os_name in raw.get("platforms", {})
def profile_variants(name: str, data: dict) -> list[str]:
    raw = data["profiles"].get(name, {})
    return list(raw.get("platforms", {}))
def resolve_profiles(
    names: list[str], data: dict, os_name: str | None = None, skip_gpu: bool = False
) -> list[dict]:
    """Resolve each profile to its explicit variant for `os_name`.

    A missing variant is a ProfileError (with a --with-wsl hint on Windows);
    there is no implicit Linux/WSL fallback. A declared `gpu_block` is merged
    into the variant by default and omitted only when `skip_gpu` records an
    explicit waiver.
    """
    profiles = data["profiles"]
    os_name = os_name or host_os()
    list_keys = {
        "include",
        "modules",
        "requires",
        "commands",
        "steps",
        "go_packages",
        "go_tags",
    }
    resolved: list[dict] = []
    for name in names:
        if name not in profiles:
            raise ProfileError(f"unknown profile: {name}")
        raw = profiles[name]
        if "compose" in raw:
            raise ProfileError(
                f"profile {name!r} is a composition; run its components or use the release profile"
            )
        variant = raw.get("platforms", {}).get(os_name)
        if variant is None:
            hint = ""
            if os_name == "windows":
                hint = (
                    " Pass --with-wsl to run the Linux variant in WSL "
                    "(explicit Linux coverage, not native Windows evidence)."
                )
            available = ", ".join(sorted(raw.get("platforms", {}))) or "none"
            raise ProfileError(
                f"profile {name!r} has no {os_name} variant (available: {available}).{hint}"
            )
        resolved_variant = dict(variant)
        gpu_block = resolved_variant.pop("gpu_block", None)
        gpu_info: dict = {"present": bool(gpu_block), "waived": False, "blocks_skipped": []}
        if gpu_block:
            gpu_info.update(
                {
                    "requires": list(gpu_block.get("requires", [])),
                    "description": str(gpu_block.get("description", "gpu_block")),
                    "hint": str(gpu_block.get("hint", "")),
                }
            )
            if skip_gpu:
                gpu_info["waived"] = True
                gpu_info["blocks_skipped"] = ["gpu_block"]
            else:
                for key in list_keys:
                    if key in gpu_block:
                        resolved_variant[key] = list(resolved_variant.get(key, [])) + list(
                            gpu_block[key]
                        )
                resolved_variant["budget_s"] = int(
                    resolved_variant.get("budget_s", 0)
                ) + int(gpu_block.get("budget_s", 0))
        resolved_variant["profile"] = name
        resolved_variant["platform_variant"] = os_name
        resolved_variant["_gpu_block"] = gpu_info
        resolved.append(resolved_variant)
    return resolved
def release_components(data: dict) -> list[str]:
    raw = data["profiles"].get("release", {})
    components = raw.get("compose")
    if not isinstance(components, list) or not components:
        raise ProfileError("release profile has no compose list")
    return [str(name) for name in components]
def command_phase(argv: list[str]) -> str:
    """Name a command phase by its script, not a flag value or the shell."""
    candidates = [x for x in argv[1:] if x and not x.startswith("-")]
    script = next(
        (x for x in candidates if Path(x).suffix.lower() in {".py", ".sh", ".ps1", ".psm1", ".exe", ".bat"}),
        candidates[0] if candidates else argv[0],
    )
    return "command:" + Path(script).stem
def _resolve_argv(argv: list[str]) -> list[str]:
    out = []
    for item in argv:
        if item == "{desktop_wrapper}":
            out.append(str(ROOT / "tests" / "e2e" / "desktop" / "run_desktop_acceptance.ps1"))
            continue
        out.append(item.replace("{python}", sys.executable).replace("{root}", str(ROOT)))
    return out
def step_entries_to_steps(
    entries: list, default_timeout: float, arch: str | None = None
) -> list[Step]:
    """Accept both `commands` lists and named `steps` objects.

    Steps with a `host_arch` field run only on that architecture.
    """
    current_arch = arch or host_arch()
    steps: list[Step] = []
    for index, entry in enumerate(entries, start=1):
        if isinstance(entry, dict):
            if entry.get("host_arch") and entry["host_arch"] != current_arch:
                continue
            run = entry.get("run")
            if not isinstance(run, list) or not run:
                raise ProfileError(f"step #{index} has no `run` list")
            name = str(entry.get("name") or command_phase(run))
            timeout = entry.get("timeout_s", default_timeout)
            expected = entry.get("expected_s")
            outputs = [str(item) for item in entry.get("outputs", [])]
            extra = {}
            if entry.get("requires"):
                extra["requires"] = [str(item) for item in entry.get("requires", [])]
            if entry.get("workflow"):
                extra["workflow"] = str(entry["workflow"])
            if entry.get("workflow_flavor"):
                extra["workflow_flavor"] = str(entry["workflow_flavor"])
        elif isinstance(entry, (list, tuple)):
            run = list(entry)
            name = command_phase(run)
            timeout = default_timeout
            expected = None
            outputs = []
            extra = {}
        else:  # pragma: no cover - guarded by the profiles meta-test
            raise ProfileError(f"step #{index} must be a list or object, got {type(entry).__name__}")
        steps.append(
            Step(
                name=name,
                argv=_resolve_argv([str(item) for item in run]),
                timeout_s=float(timeout) if timeout else None,
                expected_s=float(expected) if expected else None,
                outputs=outputs,
                extra=extra,
            )
        )
    return dedupe_steps(steps)
def dedupe_steps(steps: list[Step]) -> list[Step]:
    """Run an identical command once when merged targets share a step."""
    out: list[Step] = []
    seen: dict[tuple[str, ...], Step] = {}
    for step in steps:
        key = tuple(step.argv)
        if key in seen:
            existing = seen[key]
            existing.outputs = list(dict.fromkeys([*existing.outputs, *step.outputs]))
            continue
        seen[key] = step
        out.append(step)
    return out
