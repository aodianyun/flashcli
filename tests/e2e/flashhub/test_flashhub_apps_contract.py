"""Live FlashHub application contract.

Verifies every published application manifest matches the v1 standard:
format/version, supported OS/arch, install commands, and default bundles.
This file is only collected by the ``flashhub``/``release`` profiles.
"""

from __future__ import annotations

import json
import re
import urllib.request

API = "https://flashhub-api.aodianyun.com/api/v1"
# Applications are globally keyed by name (the publisher user is display-only).
# Model ids inside the manifest still use namespace/name[:version].
MODEL_REF = re.compile(r"^[^/:]+/[^/:]+(?::[^/:]+)?$")


def _get(url: str) -> dict:
    req = urllib.request.Request(url, headers={"User-Agent": "flashcli-tests"})
    with urllib.request.urlopen(req, timeout=60) as resp:
        return json.load(resp)


def test_live_app_manifests_match_standard() -> None:
    listing = _get(f"{API}/apps?page=1&page_size=50")["data"]
    apps = listing["list"]
    assert apps, "FlashHub returned no applications"

    for app in apps:
        name = app["name"]
        version = app["version"]
        assert app.get("user", {}).get("username"), (name, "publisher missing")
        data = _get(f"{API}/apps/{name}:{version}")["data"]

        assert data["format"] == "flashcli-application", (name,)
        assert data["app_format_version"] == 1, (name,)
        assert data["protocol_version"] == 1, (name,)
        assert data["name"] == name, (name, data.get("name"))
        assert data["version"] == version, (name, data.get("version"))
        assert data["supported"]["os"], (name,)
        assert data["supported"]["arch"], (name,)
        assert data["install"]["commands"], (name,)
        assert data["model"]["bundles"], (name,)

        for bundle in data["model"]["bundles"]:
            # `model` is canonical; `bundle` is the legacy v1 alias.
            ref = bundle.get("model") or bundle.get("bundle")
            assert ref, (name, bundle)
            assert MODEL_REF.fullmatch(ref), (name, ref)

        # Defaults must be resolvable (at least one default, or a first fallback).
        defaults = [b for b in data["model"]["bundles"] if b.get("default")]
        assert defaults or data["model"]["bundles"], (name, version)
