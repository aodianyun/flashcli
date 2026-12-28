from __future__ import annotations

import importlib.util
import json
from pathlib import Path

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


def test_materialized_tree_lists_archived_markdown_without_git(
    tmp_path: Path, monkeypatch
) -> None:
    layout = _layout()
    root = tmp_path / "materialized"
    doc = root / "docs" / "guide.md"
    doc.parent.mkdir(parents=True)
    doc.write_text("One complete paragraph.\n", encoding="utf-8")
    (root / layout.MATERIALIZED_MANIFEST).write_text(
        json.dumps(
            {
                "schema": 1,
                "files": [{"path": "docs/guide.md", "kind": "file"}],
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(layout, "ROOT", root)
    assert layout.markdown_files() == [doc]
    assert layout.changed_files() == []
