"""Windows Python-bundle support helpers (no GPU/network required)."""

from __future__ import annotations

import os
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

from flashcli_bundle import native as native_mod
from flashcli_bundle import native_naming as naming
from flashcli_bundle import native_validate as validate
from flashcli_bundle.cuda_userland import (
    _WINDOWS_DLLS_BY_FAMILY,
    _windows_find_dll,
)
from flashcli_bundle.runtime import detect
from flashcli_bundle.windows_runtime import candidate_dll_dirs


WIN_ENV = "sm120-cu130-windows-x86_64-py312"


def test_pyd_artifact_naming_and_discovery(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    path = cell / f"flash_rt_kernels-v1.2.0-{WIN_ENV}.pyd"
    path.write_bytes(b"x")

    parsed = naming.parse_native_tag_from_filename(path.name)
    assert parsed is not None
    assert parsed.module_base == "flash_rt_kernels"
    assert parsed.catalog_key() == WIN_ENV
    assert parsed.python_minor == "312"

    arts = naming.list_native_artifacts(cell, env_key=WIN_ENV)
    assert [p.name for _tag, p in arts["flash_rt_kernels"]] == [path.name]
    assert naming.discover_native_module_bases(cell, env_key=WIN_ENV) == (
        "flash_rt_kernels",
    )
    assert naming.find_native_so_files(
        tmp_path,
        "flash_rt_kernels",
        native_lib_rel=f"runtime/{WIN_ENV}",
        artifact_tag="v1.2.0",
    ) == [path]
    assert native_mod.runtime_has_native_artifacts(cell)


def test_runtime_native_discovery_is_directory_and_extension_driven(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    first = cell / "flash_rt_fa2.cp312-win_amd64.pyd"
    second = cell / "flash_rt_omnivoice.cp312-win_amd64.pyd"
    other_abi = cell / "flash_rt_custom.cp311-win_amd64.pyd"
    legacy_tag = cell / f"flash_rt_kernels-v1.2.0-{WIN_ENV}.pyd"
    for path in (first, second, other_abi, legacy_tag):
        path.write_bytes(b"x")

    assert naming.logical_native_module_name(first.name) == "flash_rt_fa2"
    assert naming.logical_native_module_name("flash_rt_fa2.cpython-312-x86_64-linux-gnu.so") == "flash_rt_fa2"
    assert naming.logical_native_module_name(first.name, env_key=WIN_ENV) == "flash_rt_fa2"
    assert naming.logical_native_module_name(other_abi.name) == "flash_rt_custom"

    arts = naming.list_native_artifacts(cell, env_key=WIN_ENV)
    assert [p.name for _tag, p in arts["flash_rt_fa2"]] == [first.name]
    assert naming.discover_native_module_bases(cell, env_key=WIN_ENV) == (
        "flash_rt_custom",
        "flash_rt_fa2",
        "flash_rt_kernels",
        "flash_rt_omnivoice",
    )
    assert native_mod.runtime_has_native_artifacts(cell)

    bundle = SimpleNamespace(bundle_root=tmp_path)
    assert validate._validate_runtime_cell(bundle, WIN_ENV, cell) == []


def test_validate_runtime_cell_accepts_arbitrary_native_filenames(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    (cell / "flash_rt_custom.anything.pyd").write_bytes(b"x")
    (cell / "flash_rt_kernels-v1.2.0-arbitrary-tag.pyd").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    assert validate._validate_runtime_cell(bundle, WIN_ENV, cell) == []


def test_validate_runtime_cell_rejects_non_flash_rt_extension(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    (cell / "flash_rt_kernels.cp312-win_amd64.pyd").write_bytes(b"x")
    (cell / "random.pyd").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    errors = validate._validate_runtime_cell(bundle, WIN_ENV, cell)
    assert any("must start with flash_rt" in e and "random.pyd" in e for e in errors), errors
    assert naming.discover_native_module_bases(cell, env_key=WIN_ENV) == (
        "flash_rt_kernels",
    )
    assert "random" not in naming.list_native_artifacts(cell, env_key=WIN_ENV)


def test_pyd_artifact_naming_compatibility_helper_still_parses_build_tags(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    first = cell / "flash_rt_fa2.cp312-win_amd64.pyd"
    first.write_bytes(b"x")
    arts = naming.list_native_artifacts(cell, env_key=WIN_ENV)
    assert [p.name for _tag, p in arts["flash_rt_fa2"]] == [first.name]
    canonical = naming.parse_native_tag_from_filename(
        f"flash_rt_kernels-dev-{WIN_ENV}.pyd"
    )
    assert canonical is not None
    assert canonical.module_base == "flash_rt_kernels"
    assert canonical.python_minor == "312"


def test_windows_extension_spec_accepts_pyd_and_legacy_so(tmp_path: Path) -> None:
    from importlib.machinery import ExtensionFileLoader

    for suffix in (".pyd", ".so"):
        path = tmp_path / f"flash_rt_kernels-v1.2.0-{WIN_ENV}{suffix}"
        path.write_bytes(b"x")
        spec = native_mod._extension_spec(path, "flash_rt_kernels", windows=True)
        assert spec is not None and isinstance(spec.loader, ExtensionFileLoader)
        assert spec.origin == str(path)


def test_extension_spec_uses_explicit_platform_for_so(tmp_path: Path) -> None:
    path = tmp_path / f"flash_rt_kernels-v1.2.0-{WIN_ENV}.so"
    path.write_bytes(b"x")
    for windows in (True, False):
        spec = native_mod._extension_spec(path, "flash_rt_kernels", windows=windows)
        assert spec is not None and spec.loader is not None


def test_validate_runtime_cell_rejects_so_in_windows_cell(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    (cell / f"flash_rt_kernels-v1.2.0-{WIN_ENV}.so").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    errors = validate._validate_runtime_cell(bundle, WIN_ENV, cell)
    assert any("requires .pyd native artifacts" in e for e in errors), errors


def test_validate_runtime_cell_rejects_pyd_in_linux_cell(tmp_path: Path) -> None:
    linux_env = "sm120-cu130-linux-x86_64-py312"
    cell = tmp_path / "runtime" / linux_env
    cell.mkdir(parents=True)
    (cell / f"flash_rt_kernels-v1.2.0-{linux_env}.pyd").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    errors = validate._validate_runtime_cell(bundle, linux_env, cell)
    assert any("requires .so native artifacts" in e for e in errors), errors


def test_validate_runtime_cell_accepts_pyd(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    (cell / f"flash_rt_kernels-v1.2.0-{WIN_ENV}.pyd").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    assert validate._validate_runtime_cell(bundle, WIN_ENV, cell) == []


def test_validate_runtime_cell_rejects_wrong_substrate_suffix(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    substrate = cell / "substrate"
    substrate.mkdir(parents=True)
    (cell / f"flash_rt_kernels-v1.2.0-{WIN_ENV}.pyd").write_bytes(b"x")
    (substrate / "helper.so").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    errors = validate._validate_runtime_cell(bundle, WIN_ENV, cell)
    assert any("requires .pyd native artifacts" in e and "helper.so" in e for e in errors), errors


def test_validate_runtime_cell_accepts_plain_pyd_name(tmp_path: Path) -> None:
    cell = tmp_path / "runtime" / WIN_ENV
    cell.mkdir(parents=True)
    (cell / "flash_rt_plain.pyd").write_bytes(b"x")
    bundle = SimpleNamespace(bundle_root=tmp_path)
    assert validate._validate_runtime_cell(bundle, WIN_ENV, cell) == []


def test_probe_rejects_malformed_extension_content(tmp_path: Path) -> None:
    path = tmp_path / "flash_rt_bogus.pyd"
    path.write_bytes(b"not a native extension")
    minor = f"{sys.version_info.major}{sys.version_info.minor:02d}"
    error = validate.probe_native_so_abi(
        path,
        python_minor=minor,
        python_for_minor=lambda _minor: Path(sys.executable),
    )
    assert error is not None
    assert path.name in error


def test_classify_windows_dll_failure_as_cuda_runtime() -> None:
    msg = "ImportError: DLL load failed while importing flash_rt_kernels: cudart64_12.dll not found"
    assert validate._classify_probe_failure(msg, "") == "cuda_runtime"


def test_windows_dll_tables_and_lookup(tmp_path: Path) -> None:
    assert any("cudart64_" in n for n in _WINDOWS_DLLS_BY_FAMILY["12"])
    assert any("cublas64_13" in n for n in _WINDOWS_DLLS_BY_FAMILY["13"])
    dll = tmp_path / "CUDART64_12.DLL"
    dll.write_bytes(b"x")
    assert _windows_find_dll([tmp_path], "cudart64_12.dll") == dll


def test_detect_cuda_banner_parses_windows_umd_line() -> None:
    text = "| NVIDIA-SMI 572.00 | Driver Version: 572.00 | CUDA UMD Version: 13.1 |"
    assert detect._parse_cuda_banner(text) == (13, 1)
    assert detect._parse_cuda_banner("| CUDA Version: 12.8 |") == (12, 8)
    assert detect._parse_cuda_banner("no banner") is None


def test_detect_gpu_path_uses_systemroot_on_windows(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(detect.shutil, "which", lambda _name: None)
    monkeypatch.setenv("SystemRoot", str(tmp_path))
    smi = tmp_path / "System32" / "nvidia-smi.exe"
    smi.parent.mkdir(parents=True)
    smi.write_bytes(b"x")
    assert detect._nvidia_smi_path("Windows") == str(smi)


def test_detect_gpu_or_raise_accepts_windows(monkeypatch: pytest.MonkeyPatch) -> None:
    info = detect.GpuInfo(
        sm="120",
        cuda_tag="130",
        os_name="windows",
        arch="x86_64",
        recommended_torch_index="cu128",
    )
    monkeypatch.setattr(detect, "detect_gpu", lambda: info)
    assert detect.detect_gpu_or_raise() == info


def test_ensure_windows_dll_dirs_registers_and_prepends_path(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from flashcli_bundle import windows_runtime

    runtime = tmp_path / "runtime"
    runtime.mkdir()
    calls: list[str] = []
    monkeypatch.setattr(windows_runtime, "_is_windows", lambda: True)
    monkeypatch.setattr(
        windows_runtime.os,
        "add_dll_directory",
        lambda path: calls.append(path) or object(),
        raising=False,
    )
    monkeypatch.setenv("PATH", "C:\\Windows")
    dirs = windows_runtime.ensure_windows_dll_dirs(runtime_dir=runtime)
    resolved = str(runtime.resolve())
    assert resolved in [str(d) for d in dirs]
    assert any(call.lower() == resolved.lower() for call in calls)
    assert os.environ["PATH"].lower().startswith(resolved.lower())


def test_candidate_dll_dirs_includes_runtime_substrate(tmp_path: Path) -> None:
    runtime = tmp_path / "runtime"
    substrate = runtime / "substrate"
    substrate.mkdir(parents=True)
    dirs = candidate_dll_dirs(runtime_dir=runtime)
    keys = {str(d).lower() for d in dirs}
    assert str(runtime.resolve()).lower() in keys
    assert str(substrate.resolve()).lower() in keys


def test_candidate_dll_dirs_includes_cuda13_windows_arch_dir(tmp_path: Path) -> None:
    purelib = tmp_path / "site-packages"
    arch_dir = purelib / "nvidia" / "cu13" / "bin" / "x86_64"
    arch_dir.mkdir(parents=True)
    dirs = candidate_dll_dirs(purelib=purelib)
    keys = {str(d).lower() for d in dirs}
    assert str(arch_dir.resolve()).lower() in keys


def test_windows_cuda_dll_dirs_include_runtime_cell(tmp_path: Path) -> None:
    from flashcli_bundle import cuda_userland

    runtime = tmp_path / "runtime"
    substrate = runtime / "substrate"
    substrate.mkdir(parents=True)
    dirs = cuda_userland._windows_dll_dirs(Path(sys.executable), runtime)
    keys = {str(d).lower() for d in dirs}
    assert str(runtime.resolve()).lower() in keys
    assert str(substrate.resolve()).lower() in keys


def test_windows_cuda_dll_dirs_find_cu13_arch_layout(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from flashcli_bundle import cuda_userland, windows_runtime

    purelib = tmp_path / "site-packages"
    arch_dir = purelib / "nvidia" / "cu13" / "bin" / "x86_64"
    arch_dir.mkdir(parents=True)
    dll = arch_dir / "cublas64_13.dll"
    dll.write_bytes(b"x")
    monkeypatch.setattr(cuda_userland, "site_packages_root", lambda _python: purelib)
    monkeypatch.setattr(
        windows_runtime,
        "candidate_dll_dirs",
        lambda **kwargs: windows_runtime._unique_existing_dirs(
            [purelib / "torch" / "lib", *windows_runtime.nvidia_windows_dll_dirs(purelib)]
        ),
    )
    dirs = cuda_userland._windows_dll_dirs(tmp_path / "python")
    assert arch_dir.resolve() in dirs
    assert cuda_userland._windows_find_dll(dirs, "CUBLAS64_13.DLL") == dll


def test_bundle_venv_python_uses_platform_layout(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from flashcli_bundle.infer.runtime import bundle_venv

    for windows, relative in (
        (True, Path("Scripts") / "python.exe"),
        (False, Path("bin") / "python3"),
    ):
        root = tmp_path / ("venv-windows" if windows else "venv-unix")
        exe = root / relative
        exe.parent.mkdir(parents=True)
        exe.write_bytes(b"x")
        monkeypatch.setattr(bundle_venv, "venv_path", lambda _rid, root=root: root)
        assert bundle_venv.venv_python("rt", windows=windows) == exe
