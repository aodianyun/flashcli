from __future__ import annotations

import importlib.util

from support.paths import ROOT


def _layout():
    spec = importlib.util.spec_from_file_location(
        "flashcli_markdown_layout", ROOT / "scripts" / "test_markdown_layout.py"
    )
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_repository_markdown_has_no_manual_prose_wrapping() -> None:
    layout = _layout()
    assert [path.relative_to(ROOT).as_posix() for path in layout.changed_files()] == []


def test_reflow_joins_prose_but_preserves_blocks() -> None:
    layout = _layout()
    source = (
        "中文第一行\n第二行。\n\n"
        "English first line\nsecond line.\n\n"
        "```text\nkeep\nthis split\n```\n\n"
        "| a | b |\n|---|---|\n"
    )
    assert layout.reflow_markdown(source) == (
        "中文第一行第二行。\n\n"
        "English first line second line.\n\n"
        "```text\nkeep\nthis split\n```\n\n"
        "| a | b |\n|---|---|\n"
    )
