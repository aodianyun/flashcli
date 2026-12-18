"""Network-only requirement probes: real PyPI installs.

Collected by the ``flashhub`` and ``release`` profiles.
"""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

import pytest

from flashcli_bundle.runtime.requirements_spec import (
    requirement_import_satisfied,
)


@pytest.mark.network
def test_requirement_satisfied_dm_tree_when_installed(tmp_path: Path) -> None:
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = (venv / "Scripts" / "python.exe") if os.name == "nt" else (venv / "bin" / "python")
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "dm-tree"],
        check=True,
        timeout=300,
    )
    assert requirement_import_satisfied("dm-tree", python=py)


@pytest.mark.network
def test_requirement_satisfied_opencv_headless_when_installed(tmp_path: Path) -> None:
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = (venv / "Scripts" / "python.exe") if os.name == "nt" else (venv / "bin" / "python")
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "opencv-python-headless==4.10.0.84"],
        check=True,
        timeout=300,
    )
    assert requirement_import_satisfied("opencv-python-headless>=4.5,<4.13", python=py)


@pytest.mark.network
def test_requirement_satisfied_by_distribution_metadata(tmp_path: Path) -> None:
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = (venv / "Scripts" / "python.exe") if os.name == "nt" else (venv / "bin" / "python")
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "packaging>=23.0"],
        check=True,
        timeout=300,
    )
    assert requirement_import_satisfied("packaging>=23.0", python=py)


@pytest.mark.network
def test_requirement_unsatisfied_when_version_below_specifier(tmp_path: Path) -> None:
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = (venv / "Scripts" / "python.exe") if os.name == "nt" else (venv / "bin" / "python")
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "packaging==23.2"],
        check=True,
        timeout=300,
    )
    assert not requirement_import_satisfied("packaging>=24.0", python=py)


@pytest.mark.network
def test_requirement_satisfied_when_bundle_root_shadows_pypi_name(
    tmp_path: Path,
) -> None:
    """Import probe must not prepend bundle_root (shadows a module on PYTHONPATH)."""
    venv = tmp_path / "venv"
    bundle = tmp_path / "bundle"
    bundle.mkdir()
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = (venv / "Scripts" / "python.exe") if os.name == "nt" else (venv / "bin" / "python")
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "packaging==23.2", "dm-tree"],
        check=True,
        timeout=300,
    )
    (bundle / "packaging.py").write_text("raise ImportError('shadow')\n", encoding="utf-8")
    (bundle / "tree.py").write_text("raise ImportError('shadow')\n", encoding="utf-8")
    assert requirement_import_satisfied(
        "packaging>=23.0", python=py, bundle_root=bundle
    )
    assert requirement_import_satisfied("dm-tree", python=py, bundle_root=bundle)


@pytest.mark.network
def test_requirement_satisfied_ignores_host_pythonpath_shadow(tmp_path: Path) -> None:
    venv = tmp_path / "venv"
    shadow = tmp_path / "shadow"
    shadow.mkdir()
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = (venv / "Scripts" / "python.exe") if os.name == "nt" else (venv / "bin" / "python")
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "packaging==23.2", "dm-tree"],
        check=True,
        timeout=300,
    )
    (shadow / "packaging.py").write_text("raise ImportError('shadow')\n", encoding="utf-8")
    (shadow / "tree.py").write_text("raise ImportError('shadow')\n", encoding="utf-8")
    prev = os.environ.get("PYTHONPATH")
    os.environ["PYTHONPATH"] = str(shadow)
    try:
        assert requirement_import_satisfied("packaging>=23.0", python=py)
        assert requirement_import_satisfied("dm-tree", python=py)
    finally:
        if prev is None:
            os.environ.pop("PYTHONPATH", None)
        else:
            os.environ["PYTHONPATH"] = prev
