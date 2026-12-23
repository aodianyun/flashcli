from __future__ import annotations

from pathlib import Path

import pytest

from support.cli_lifecycle import Lifecycle, build_go_binary, bundle_wheel_pair, host_executable


@pytest.fixture(scope="session")
def artifacts(tmp_path_factory: pytest.TempPathFactory) -> dict[str, object]:
    build_dir = tmp_path_factory.mktemp("cli-lifecycle-bin")
    v1 = build_go_binary(build_dir / host_executable("flashcli-v1"), "./cmd/flashcli", "9.9.1-test")
    v2 = build_go_binary(build_dir / host_executable("flashcli-v2"), "./cmd/flashcli", "9.9.2-test")
    server = build_go_binary(build_dir / host_executable("flashserver-test"), "./cmd/flashserver")
    wheel1, wheel2 = bundle_wheel_pair()
    return {
        "v1": v1,
        "v2": v2,
        "server": server,
        "wheel1": wheel1,
        "wheel2": wheel2,
    }


@pytest.fixture
def lc(tmp_path: Path) -> Lifecycle:
    lifecycle = Lifecycle(tmp_path)
    try:
        yield lifecycle
    finally:
        lifecycle.cleanup()
