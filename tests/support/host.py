"""Host facts that fixtures must agree with.

A test fixture that declares a runtime environment cell (or a manifest ``match``
block) describes a cell the host has to be able to select. Building those from
this host's arch token keeps one fixture valid on amd64 and arm64 hosts instead
of pinning x86_64.
"""

from __future__ import annotations

import platform


def host_arch_token() -> str:
    """Runtime-cell arch token for this host.

    Mirrors the host mapping (``preflight.normalizeArch``): ``amd64`` reports
    ``x86_64`` and ``arm64`` reports ``aarch64``.
    """
    machine = platform.machine().strip().lower()
    if machine in ("x86_64", "amd64"):
        return "x86_64"
    if machine in ("aarch64", "arm64"):
        return "aarch64"
    return machine


def host_cell(platform_tail: str, python_abi: str) -> str:
    """Build a runtime environment key (``<platform>-linux-<arch>-py<abi>``)."""
    return f"{platform_tail}-linux-{host_arch_token()}-py{python_abi}"


def host_goarch() -> str:
    """GOARCH name for this host (``amd64`` / ``arm64``).

    Used to name and look up the local dev/test binaries, which must run on the
    host that built them.
    """
    machine = platform.machine().strip().lower()
    if machine in ("x86_64", "amd64"):
        return "amd64"
    if machine in ("aarch64", "arm64"):
        return "arm64"
    return machine


def dev_bin_names(goos: str = "linux") -> tuple[str, str]:
    """File names of the local dev/test binaries for this host."""
    return (f"flashcli-{goos}-{host_goarch()}", f"flashserver-{goos}-{host_goarch()}")
