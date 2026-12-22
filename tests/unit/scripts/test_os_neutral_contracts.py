"""Guard shared contract tests against host-OS branches and layout assumptions."""

from __future__ import annotations

import ast
from pathlib import Path

from support.paths import ROOT, TESTS_DIR

PLATFORM_TEST_SUFFIXES = (
    "_windows_test.go",
    "_linux_test.go",
    "_unix_test.go",
    "_darwin_test.go",
    "_other_test.go",
)


def _shared_go_tests() -> list[Path]:
    return [
        path
        for path in (ROOT / "go").rglob("*_test.go")
        if not path.name.endswith(PLATFORM_TEST_SUFFIXES)
    ]


def test_shared_go_tests_have_no_host_os_branches() -> None:
    offenders: list[str] = []
    for path in _shared_go_tests():
        text = path.read_text(encoding="utf-8")
        if any(
            token in text
            for token in (
                "runtime.GOOS",
                "goruntime.GOOS",
                "runtime.GOARCH",
                "goruntime.GOARCH",
                "build.Default.GOOS",
                "build.Default.GOARCH",
            )
        ):
            offenders.append(path.relative_to(ROOT).as_posix())
    assert not offenders, "shared Go tests must not inspect the host OS: " + ", ".join(offenders)


def _os_aware_python_support(path: Path) -> bool:
    rel = path.relative_to(TESTS_DIR).as_posix()
    if path in (TESTS_DIR / "conftest.py", TESTS_DIR / "support" / "acceptance.py"):
        return True
    if rel.startswith("support/"):
        return True
    if rel.startswith("e2e/windows/") or rel.startswith("e2e/windows_gpu/"):
        return True
    if rel.startswith("e2e/desktop/"):
        return True
    if rel == "e2e/scheduler/scheduler_windows.py":
        return True
    return False


def _host_os_attributes(path: Path) -> list[tuple[int, str]]:
    tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
    hits: list[tuple[int, str]] = []
    for node in ast.walk(tree):
        if not isinstance(node, ast.Attribute):
            continue
        value = node.value
        if (
            (isinstance(value, ast.Name) and value.id == "platform" and node.attr == "system")
            or (isinstance(value, ast.Name) and value.id == "platform" and node.attr == "uname")
            or (isinstance(value, ast.Name) and value.id == "sysconfig" and node.attr == "get_platform")
            or (isinstance(value, ast.Name) and value.id == "sys" and node.attr == "platform")
            or (isinstance(value, ast.Name) and value.id == "os" and node.attr == "name")
        ):
            hits.append((node.lineno, f"{value.id}.{node.attr}"))
    return hits


def test_shared_python_tests_have_no_host_os_branches() -> None:
    offenders: list[str] = []
    for path in sorted(TESTS_DIR.rglob("*.py")):
        if _os_aware_python_support(path):
            continue
        try:
            hits = _host_os_attributes(path)
        except SyntaxError:
            continue
        if hits:
            detail = ", ".join(f"{path.relative_to(TESTS_DIR).as_posix()}:{line}:{attr}" for line, attr in hits)
            offenders.append(detail)
    assert not offenders, "shared Python tests must not inspect the host OS: " + "; ".join(offenders)
