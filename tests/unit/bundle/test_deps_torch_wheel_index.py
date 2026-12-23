"""Torch CUDA wheel index routing for bundle venv installs."""

from __future__ import annotations

import sys

from flashcli_bundle.infer.deps import (
    pypi_prereqs_for_isolated_install,
    resolve_torch_index_specs,
    torch_ecosystem_nodeps_needed,
)
from flashcli_bundle.runtime.mirror import resolve_torch_index_url
from flashcli_bundle.runtime.requirements_spec import (
    RuntimeRequirementsSpec,
    uses_torch_cuda_wheel_index,
)


from support.venvs import venv_python

def test_uses_torch_cuda_wheel_index() -> None:
    assert uses_torch_cuda_wheel_index("torchaudio>=2.4")
    assert uses_torch_cuda_wheel_index("torchvision")
    assert uses_torch_cuda_wheel_index("torchtext==2.4.0")
    assert not uses_torch_cuda_wheel_index("transformers>=4.57")
    assert not uses_torch_cuda_wheel_index("omnivoice")


def test_torch_ecosystem_nodeps_when_stack_covered() -> None:
    covered = frozenset({"torch", "torchaudio"})
    assert torch_ecosystem_nodeps_needed(["torchaudio>=2.0"], covered)
    assert not torch_ecosystem_nodeps_needed(["numpy>=1.0"], covered)
    assert not torch_ecosystem_nodeps_needed(
        ["torchaudio>=2.0"],
        frozenset({"torch"}),
    )


def test_resolve_torch_index_specs_infers_from_pypi_wheel_metadata() -> None:
    spec = RuntimeRequirementsSpec(
        torch_package="torch",
        pip_packages=["omnivoice"],
    )
    wheel_cache = {"omnivoice": ["torchaudio>=2.0", "numpy>=1.0"]}
    specs, covered = resolve_torch_index_specs(spec, wheel_cache)
    assert specs == ["torch", "torchaudio"]
    assert covered == frozenset({"torch", "torchaudio"})


def test_resolve_torch_index_specs_keeps_manifest_pins() -> None:
    spec = RuntimeRequirementsSpec(
        torch_package="torch",
        pip_packages=["torchaudio>=2.4", "omnivoice"],
    )
    wheel_cache = {"omnivoice": ["torchaudio>=2.0"]}
    specs, covered = resolve_torch_index_specs(spec, wheel_cache)
    assert specs[0] == "torch"
    assert "torchaudio>=2.4" in specs
    assert covered == frozenset({"torch", "torchaudio"})


def test_resolve_torch_index_url_cu128() -> None:
    url = resolve_torch_index_url("cu128")
    assert "cu128" in url


def test_torch_index_urls_for_cpu_and_rocm(monkeypatch) -> None:
    from flashcli_bundle.runtime.detect import torch_index_url

    monkeypatch.setenv("FLASHCLI_NO_MIRROR", "1")
    assert torch_index_url("cpu") == "https://download.pytorch.org/whl/cpu"
    assert torch_index_url("rocm7.0") == "https://download.pytorch.org/whl/rocm7.0"
    assert torch_index_url("rocm102") == "https://download.pytorch.org/whl/rocm10.2"
    assert torch_index_url("128") == "https://download.pytorch.org/whl/cu128"
    assert torch_index_url("https://example.test/whl/custom") == "https://example.test/whl/custom"
    assert resolve_torch_index_url("cpu") == "https://download.pytorch.org/whl/cpu"
    assert resolve_torch_index_url("rocm7.0") == "https://download.pytorch.org/whl/rocm7.0"
    assert resolve_torch_index_url("128") == "https://download.pytorch.org/whl/cu128"
    monkeypatch.setenv("FLASHCLI_USE_MIRROR", "1")
    monkeypatch.delenv("FLASHCLI_NO_MIRROR", raising=False)
    assert resolve_torch_index_url("128").endswith("/cu128/")
    assert resolve_torch_index_url("rocm7.0") == "https://download.pytorch.org/whl/rocm7.0"


def test_torch_index_pip_args_uses_pypi_primary(monkeypatch) -> None:
    from flashcli_bundle.infer.deps import _torch_index_pip_args

    monkeypatch.setenv("FLASHCLI_NO_MIRROR", "1")
    monkeypatch.delenv("PIP_INDEX_URL", raising=False)
    args = _torch_index_pip_args(["torch==2.7.1"], "cu128")
    idx = args.index("--index-url")
    extra_idx = args.index("--extra-index-url")
    assert "pypi.org" in args[idx + 1]
    assert "cu128" in args[extra_idx + 1]
    assert idx < extra_idx


def test_pypi_prereqs_for_isolated_install_skips_torch_and_eval_extras() -> None:
    requires = [
        "torch>=2.4",
        "torchaudio>=2.4",
        "transformers>=5.3.0",
        "numpy",
        "jiwer==3.1.0; extra == 'eval'",
    ]
    prereqs = pypi_prereqs_for_isolated_install(requires)
    assert "transformers>=5.3.0" in prereqs
    assert "numpy" in prereqs
    assert not any("torch" in p for p in prereqs)
    assert not any("jiwer" in p for p in prereqs)


def test_venv_purelib_uses_sysconfig(tmp_path: Path) -> None:
    import subprocess

    from flashcli_bundle.runtime.requirements_spec import venv_purelib

    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv_python(venv)
    site = venv_purelib(py)
    assert site is not None
    assert site.name == "site-packages"
    assert site.is_dir()


def test_query_installed_torch_ecosystem_versions_uses_pip_show(tmp_path) -> None:
    import subprocess

    from flashcli_bundle.infer.deps import _query_installed_torch_ecosystem_versions

    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv_python(venv)
    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "pip"],
        check=True,
    )
    versions = _query_installed_torch_ecosystem_versions(python=py)
    assert versions == {}

    subprocess.run(
        [str(py), "-m", "pip", "install", "-q", "numpy"],
        check=True,
    )
    versions = _query_installed_torch_ecosystem_versions(python=py)
    assert "numpy" not in versions
    assert "torch" not in versions


def test_format_torch_ecosystem_constraint_lines_pins_local_versions() -> None:
    from flashcli_bundle.infer.deps import format_torch_ecosystem_constraint_lines

    lines = format_torch_ecosystem_constraint_lines(
        {
            "torchaudio": "2.6.0+cu128",
            "torch": "2.6.0+cu128",
        }
    )
    assert lines == [
        "torch==2.6.0+cu128",
        "torchaudio==2.6.0+cu128",
    ]


def test_constraints_path_does_not_escape_venv(tmp_path) -> None:
    """venv/bin/python is a symlink to the base interpreter; resolving it would
    place the torch constraints file outside the venv."""
    import subprocess
    import sys

    from flashcli_bundle.infer.deps import torch_ecosystem_constraints_path

    venv = tmp_path / "venv"
    subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True)
    py = venv_python(venv)
    path = torch_ecosystem_constraints_path(py)
    assert path == venv / "torch-ecosystem.constraints.txt"
