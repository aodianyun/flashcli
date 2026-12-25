from __future__ import annotations

import importlib.util
import sys
from pathlib import Path

from support.paths import ROOT


def _policy():
    path = ROOT / "scripts" / "gitee_release_policy.py"
    spec = importlib.util.spec_from_file_location("flashcli_gitee_release_policy", path)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def test_retention_keeps_newest_three_host_releases_and_reserves_current() -> None:
    policy = _policy()
    tags = [
        "v1.2.5.20261224",
        "v1.2.4.20261223",
        "v1.2.3.20261217",
        "v1.1.2.20261208",
        "tools-m314dl-v0.3.19",
    ]
    assert policy.retained_host_tags(tags, "v1.2.6.20261225") == {
        "v1.2.6.20261225",
        "v1.2.5.20261224",
        "v1.2.4.20261223",
    }
    assert policy.retained_host_tags(tags, "v1.2.6.20261225", keep=1) == {
        "v1.2.6.20261225",
        "v1.2.5.20261224",
        "v1.2.4.20261223",
    }


def test_retention_uses_numeric_version_order_not_creation_order() -> None:
    policy = _policy()
    tags = ["v1.2.9.20261201", "v1.2.10.20261202", "v1.2.8.20261203"]
    assert policy.retained_host_tags(tags, "v1.2.11.20261204") == {
        "v1.2.11.20261204",
        "v1.2.10.20261202",
        "v1.2.9.20261201",
    }
    assert not policy.is_host_release("tools-m314dl-v0.3.19")
    assert not policy.is_host_release("v1.2.10")


def test_prune_deletes_only_old_host_attachments() -> None:
    policy = _policy()

    class FakeClient:
        def __init__(self):
            self.attachments = {
                1: [policy.Attachment(11, "v1.2.3.deb", 10)],
                2: [policy.Attachment(21, "v1.2.4.deb", 20)],
                3: [policy.Attachment(31, "v1.2.5.deb", 30)],
                9: [policy.Attachment(91, "m314dl.zip", 40)],
            }
            self.deleted: list[tuple[int, int]] = []

        def list_releases(self):
            return [
                {"id": 1, "tag_name": "v1.2.3.20261217"},
                {"id": 2, "tag_name": "v1.2.4.20261223"},
                {"id": 3, "tag_name": "v1.2.5.20261224"},
                {"id": 9, "tag_name": "tools-m314dl-v0.3.19"},
            ]

        def list_attachments(self, release_id):
            return self.attachments.get(release_id, [])

        def delete_attachment(self, release_id, attachment_id):
            self.deleted.append((release_id, attachment_id))

    client = FakeClient()
    lines: list[str] = []
    result = policy.prune_old_attachments(
        client, "v1.2.6.20261225", emit=lines.append
    )
    assert client.deleted == [(1, 11)]
    assert result["removed_tags"] == ["v1.2.3.20261217"]
    assert result["removed_attachments"] == 1
    assert any("v1.2.6.20261225" in line for line in lines)
