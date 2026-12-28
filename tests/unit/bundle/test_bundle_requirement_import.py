"""Installed requirement probe contracts; unit profile with real local wheels."""

from __future__ import annotations

import json
import shutil
import subprocess
import sys
from pathlib import Path

from flashcli_bundle.runtime.requirements_spec import (
    RequirementProbeStatus,
    import_name_for_requirement,
    probe_requirement,
    requirement_failure_reason,
    requirement_import_satisfied,
    requirement_installed,
)
from support.venvs import venv_python
from support.wheels import build_py3_none_any_wheel, install_local_wheel


def _scheme_path(python: Path, scheme: str) -> Path:
    code = "import json, sys, sysconfig; print(json.dumps(sysconfig.get_path(sys.argv[1])))"
    return Path(
        json.loads(
            subprocess.check_output(
                [str(python), "-I", "-c", code, scheme], text=True
            ).strip()
        )
    )


def _new_venv(tmp_path: Path) -> tuple[Path, Path]:
    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    python = venv_python(venv)
    return python, _scheme_path(python, "purelib")


def _installed_record_file(python: Path, distribution: str, suffix: str) -> Path:
    code = """
import importlib.metadata as md
import json
import sys

dist = md.distribution(sys.argv[1])
suffix = sys.argv[2].replace(chr(92), "/")
for path in dist.files or ():
    if str(path).replace(chr(92), "/").endswith(suffix):
        print(json.dumps(str(dist.locate_file(path).resolve())))
        raise SystemExit(0)
raise SystemExit(1)
"""
    return Path(
        json.loads(
            subprocess.check_output(
                [str(python), "-I", "-c", code, distribution, suffix], text=True
            ).strip()
        )
    )


def test_melband_pypi_import_name() -> None:
    assert import_name_for_requirement("melband-roformer-infer==0.1.1") == "mel_band_roformer"


def test_dm_tree_import_name() -> None:
    assert import_name_for_requirement("dm-tree") == "tree"


def test_opencv_headless_import_name() -> None:
    assert import_name_for_requirement("opencv-python-headless>=4.5,<4.13") == "cv2"


def test_opencv_contrib_import_name() -> None:
    assert import_name_for_requirement("opencv-contrib-python") == "cv2"


def test_requirement_unsatisfied_when_installed_record_is_missing(
    tmp_path: Path,
) -> None:
    """Metadata alone does not prove that the wheel payload is installed."""
    py, site = _new_venv(tmp_path)
    dist = site / "click-8.1.8.dist-info"
    dist.mkdir(parents=True)
    (dist / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: click\nVersion: 8.1.8\n",
        encoding="utf-8",
    )

    result = probe_requirement("click==8.1.8", python=py)
    assert result.status is RequirementProbeStatus.PAYLOAD_INCOMPLETE
    assert "has no RECORD" in result.detail
    assert not requirement_installed("click==8.1.8", python=py)


def test_real_python_module_is_not_executed_by_installation_probe(
    tmp_path: Path,
) -> None:
    """Installation checks files; runtime import may still fail later in infer."""
    py, _ = _new_venv(tmp_path)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="runtime-failure-fixture",
        version="1.0.0",
        site_files={
            "brokenpkg/__init__.py": b"raise RuntimeError('gpu missing')\n",
        },
        top_level=("brokenpkg",),
    )
    install_local_wheel(py, wheel)

    result = probe_requirement("runtime-failure-fixture==1.0.0", python=py)
    assert result.status is RequirementProbeStatus.SATISFIED
    assert result.version == "1.0.0"


def test_real_private_module_wheel_is_complete_after_pip_install(
    tmp_path: Path,
) -> None:
    """Distribution names and import roots need not resemble each other."""
    py, _ = _new_venv(tmp_path)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="private-module-fixture",
        version="10.2.0",
        site_files={"_rocm_sdk_libraries/__init__.py": b""},
        top_level=("_rocm_sdk_libraries",),
    )
    install_local_wheel(py, wheel)

    result = probe_requirement("private-module-fixture==10.2.0", python=py)
    assert result.status is RequirementProbeStatus.SATISFIED
    assert (
        requirement_failure_reason(
            "private-module-fixture==10.2.0", python=py
        )
        is None
    )


def test_probe_reports_missing_distribution(tmp_path: Path) -> None:
    py, _ = _new_venv(tmp_path)
    result = probe_requirement("not-installed-pkg==1.0.0", python=py)
    assert result.status is RequirementProbeStatus.DISTRIBUTION_MISSING
    reason = requirement_failure_reason(
        "not-installed-pkg==1.0.0", python=py
    )
    assert reason is not None
    assert "not installed" in reason


def test_probe_reports_installed_version_outside_specifier(tmp_path: Path) -> None:
    py, _ = _new_venv(tmp_path)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="version-fixture",
        version="1.0.0",
        data_files={"share/version-fixture/data.txt": b"data"},
    )
    install_local_wheel(py, wheel)

    result = probe_requirement("version-fixture>=2.0", python=py)
    assert result.status is RequirementProbeStatus.VERSION_MISMATCH
    assert result.version == "1.0.0"


def test_real_native_data_wheel_is_complete_after_pip_install(tmp_path: Path) -> None:
    """A real wheel installed by pip may carry only libraries outside site-packages."""
    py, _ = _new_venv(tmp_path)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="native-runtime-fixture",
        version="2026.1.1",
        data_files={
            "Library/bin/sycl9.dll": b"sycl runtime",
            "Library/bin/sycl-jit.dll": b"sycl jit runtime",
        },
    )
    install_local_wheel(py, wheel)

    result = probe_requirement("native-runtime-fixture==2026.1.1", python=py)
    assert result.status is RequirementProbeStatus.SATISFIED
    assert result.version == "2026.1.1"
    assert requirement_import_satisfied("native-runtime-fixture==2026.1.1", python=py)
    assert requirement_failure_reason(
        "native-runtime-fixture==2026.1.1", python=py
    ) is None


def test_real_versioned_shared_library_wheel_is_complete(tmp_path: Path) -> None:
    """NVIDIA-style runtime wheels ship versioned libraries without modules."""
    py, _ = _new_venv(tmp_path)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="nvidia-runtime-fixture",
        version="12.9.79",
        site_files={
            "nvidia/cuda_runtime/lib/libcudart.so.12": b"cuda runtime",
        },
    )
    install_local_wheel(py, wheel)

    result = probe_requirement("nvidia-runtime-fixture==12.9.79", python=py)
    assert result.status is RequirementProbeStatus.SATISFIED


def test_real_data_only_wheel_is_complete(tmp_path: Path) -> None:
    """License/data wheels have no native library or Python module to import."""
    py, _ = _new_venv(tmp_path)
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name="intel-license-fixture",
        version="2026.1.1",
        data_files={"share/licenses/intel/license.txt": b"license terms\n"},
    )
    install_local_wheel(py, wheel)

    assert requirement_installed("intel-license-fixture==2026.1.1", python=py)


def test_real_native_wheel_is_unsatisfied_when_installed_payload_is_missing(
    tmp_path: Path,
) -> None:
    python, _ = _new_venv(tmp_path)
    name = "native-runtime-fixture"
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name=name,
        version="1.0.0",
        data_files={"Library/bin/runtime.dll": b"native runtime"},
    )
    install_local_wheel(python, wheel)
    artifact = _installed_record_file(python, name, "Library/bin/runtime.dll")
    artifact.unlink()

    result = probe_requirement(f"{name}==1.0.0", python=python)
    assert result.status is RequirementProbeStatus.PAYLOAD_INCOMPLETE
    assert "installed payload file is missing" in result.detail
    reason = requirement_failure_reason(f"{name}==1.0.0", python=python)
    assert reason is not None
    assert "installed payload file is missing" in reason


def test_real_native_wheel_is_unsatisfied_when_payload_size_differs(
    tmp_path: Path,
) -> None:
    python, _ = _new_venv(tmp_path)
    name = "native-runtime-fixture"
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name=name,
        version="1.0.0",
        data_files={"Library/bin/runtime.dll": b"complete runtime"},
    )
    install_local_wheel(python, wheel)
    artifact = _installed_record_file(python, name, "Library/bin/runtime.dll")
    artifact.write_bytes(b"short")

    result = probe_requirement(f"{name}==1.0.0", python=python)
    assert result.status is RequirementProbeStatus.PAYLOAD_INCOMPLETE
    assert "installed payload size does not match RECORD" in result.detail


def test_real_python_wheel_missing_installed_module_is_incomplete(
    tmp_path: Path,
) -> None:
    """Python module files use the same installed RECORD contract as native payloads."""
    python, site = _new_venv(tmp_path)
    name = "python-wheel-fixture"
    wheel = build_py3_none_any_wheel(
        tmp_path,
        name=name,
        version="1.0.0",
        site_files={"fixture_pkg/__init__.py": b"VALUE = 1\n"},
        top_level=("fixture_pkg",),
    )
    install_local_wheel(python, wheel)
    shutil.rmtree(site / "fixture_pkg")

    result = probe_requirement(f"{name}==1.0.0", python=python)
    assert result.status is RequirementProbeStatus.PAYLOAD_INCOMPLETE
    assert "fixture_pkg/__init__.py" in result.detail
