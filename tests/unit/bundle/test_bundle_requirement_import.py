"""Pip requirement satisfaction for bundle venv (PyPI name vs import name)."""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

from flashcli_bundle.runtime.requirements_spec import (
    import_name_for_requirement,
    import_names_for_requirement,
    requirement_import_failure_reason,
    requirement_import_satisfied,
)


def test_melband_pypi_import_name() -> None:
    assert import_name_for_requirement("melband-roformer-infer==0.1.1") == "mel_band_roformer"


def test_dm_tree_import_name() -> None:
    assert import_name_for_requirement("dm-tree") == "tree"


def test_opencv_headless_import_name() -> None:
    assert import_name_for_requirement("opencv-python-headless>=4.5,<4.13") == "cv2"


def test_opencv_contrib_import_name() -> None:
    assert import_name_for_requirement("opencv-contrib-python") == "cv2"


def test_requirement_unsatisfied_when_metadata_ok_but_import_missing(tmp_path: Path) -> None:
    """Metadata alone must not satisfy a spec (guards broken/partial installs)."""
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")
    site = Path(
        subprocess.check_output(
            [str(py), "-c", "import sysconfig; print(sysconfig.get_path('purelib'))"],
            text=True,
        ).strip()
    )
    dist = site / "click-8.1.8.dist-info"
    dist.mkdir(parents=True)
    (dist / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: click\nVersion: 8.1.8\n",
        encoding="utf-8",
    )
    assert not requirement_import_satisfied("click==8.1.8", python=py)


def test_requirement_satisfied_when_module_init_would_fail_at_runtime(
    tmp_path: Path,
) -> None:
    """find_spec verifies pip layout; runtime import may still fail later in infer."""
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")
    site = Path(
        subprocess.check_output(
            [str(py), "-c", "import sysconfig; print(sysconfig.get_path('purelib'))"],
            text=True,
        ).strip()
    )
    pkg = site / "brokenpkg"
    pkg.mkdir(parents=True)
    (pkg / "__init__.py").write_text("raise RuntimeError('gpu missing')\n", encoding="utf-8")
    dist = site / "brokenpkg-1.0.0.dist-info"
    dist.mkdir(parents=True)
    (dist / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: brokenpkg\nVersion: 1.0.0\n",
        encoding="utf-8",
    )
    (dist / "top_level.txt").write_text("brokenpkg\n", encoding="utf-8")
    assert requirement_import_satisfied("brokenpkg==1.0.0", python=py)


def test_requirement_satisfied_when_only_import_root_is_private(
    tmp_path: Path,
) -> None:
    """top_level.txt may list only private modules (ROCm `_rocm_sdk_libraries`)."""
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")
    site = Path(
        subprocess.check_output(
            [str(py), "-c", "import sysconfig; print(sysconfig.get_path('purelib'))"],
            text=True,
        ).strip()
    )
    pkg = site / "_rocm_sdk_libraries"
    pkg.mkdir(parents=True)
    (pkg / "__init__.py").write_text("", encoding="utf-8")
    dist = site / "rocm_sdk_device_gfx1151-10.2.0.dist-info"
    dist.mkdir(parents=True)
    (dist / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: rocm-sdk-device-gfx1151\nVersion: 10.2.0\n",
        encoding="utf-8",
    )
    (dist / "top_level.txt").write_text("_rocm_sdk_libraries\n", encoding="utf-8")

    # The heuristic name (`rocm_sdk_device_gfx1151`) does not exist; only the
    # private top-level module does, and it must still satisfy the requirement.
    assert import_names_for_requirement("rocm-sdk-device-gfx1151") == [
        "rocm_sdk_device_gfx1151"
    ]
    assert requirement_import_satisfied(
        "rocm-sdk-device-gfx1151==10.2.0", python=py
    )
    assert (
        requirement_import_failure_reason(
            "rocm-sdk-device-gfx1151==10.2.0", python=py
        )
        is None
    )


def test_requirement_unsatisfied_when_private_top_level_module_missing(
    tmp_path: Path,
) -> None:
    """Declaring a private module does not excuse a missing install."""
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")
    site = Path(
        subprocess.check_output(
            [str(py), "-c", "import sysconfig; print(sysconfig.get_path('purelib'))"],
            text=True,
        ).strip()
    )
    dist = site / "rocm_sdk_device_gfx1151-10.2.0.dist-info"
    dist.mkdir(parents=True)
    (dist / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: rocm-sdk-device-gfx1151\nVersion: 10.2.0\n",
        encoding="utf-8",
    )
    (dist / "top_level.txt").write_text("_rocm_sdk_libraries\n", encoding="utf-8")

    assert not requirement_import_satisfied(
        "rocm-sdk-device-gfx1151==10.2.0", python=py
    )


def test_requirement_failure_reason_reports_missing_distribution(tmp_path: Path) -> None:
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv / ("Scripts/python.exe" if sys.platform == "win32" else "bin/python")
    reason = requirement_import_failure_reason("not-installed-pkg==1.0.0", python=py)
    assert reason is not None
    assert "not installed" in reason
