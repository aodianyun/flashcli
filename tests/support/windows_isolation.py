"""Shared environment isolation for Windows tests with disposable state.

Windows E2E tests redirect per-user directories to temp paths. Those tests
must also ignore machine-global FlashServer install records (for example an
existing WSL-flavor flashcli-desktop installer) so results do not depend on
what is installed on the developer/release host.
"""

from __future__ import annotations

import os
from typing import Mapping

WINDOWS_ISOLATION_DEFAULTS = {
    "FLASHCLI_WINDOWS_FLAVOR_PROBE": "0",
    "NO_PROXY": "127.0.0.1,localhost",
    "no_proxy": "127.0.0.1,localhost",
}


def isolated_windows_env(
    *,
    localappdata: str | os.PathLike[str],
    home: str | os.PathLike[str],
    base: Mapping[str, str] | None = None,
    extra: Mapping[str, str] | None = None,
) -> dict[str, str]:
    """Return an env for a temp-state Windows E2E run.

    ``LOCALAPPDATA`` and ``FLASHCLI_HOME`` point at disposable directories and
    ``FLASHCLI_WINDOWS_FLAVOR_PROBE=0`` prevents the product's flavor guard
    from reading a real host registry install record.
    """

    env = dict(os.environ if base is None else base)
    env.update(WINDOWS_ISOLATION_DEFAULTS)
    env.update(
        {
            "LOCALAPPDATA": str(localappdata),
            "FLASHCLI_HOME": str(home),
        }
    )
    if extra:
        env.update(extra)
    return env
