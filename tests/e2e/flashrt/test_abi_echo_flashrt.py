"""Real FlashRT ABI echo: dlopen + prefix probe.

Only the ``flashrt`` profile collects this file; it requires a C compiler and
the FlashRT headers.
"""

from __future__ import annotations

import ctypes
import os
import shutil
import subprocess
from pathlib import Path

from support.paths import CONFORMANCE_FIXTURES

DEFAULT_DIRS = [
    "/app/FlashRT/runtime/include",
    "/app/FlashRT/exec/include",
]


def test_abi_echo_dlopen_prefix() -> None:
    cc = shutil.which("cc") or shutil.which("gcc")
    assert cc, "flashrt profile requires cc/gcc"
    dirs = os.environ.get("FLASHRT_INCLUDE_DIRS", ":".join(DEFAULT_DIRS)).split(":")
    header = next(
        (
            Path(d) / "flashrt" / "model_runtime.h"
            for d in dirs
            if d and (Path(d) / "flashrt" / "model_runtime.h").is_file()
        ),
        None,
    )
    assert header, "flashrt profile requires FlashRT headers (set FLASHRT_INCLUDE_DIRS)"

    src = CONFORMANCE_FIXTURES / "abi_echo" / "src" / "abi_echo.c"
    so = CONFORMANCE_FIXTURES / "abi_echo" / "src" / "libabi_echo.so"
    include_args = [f"-I{d}" for d in dirs if d]
    subprocess.run(
        [cc, "-shared", "-fPIC", "-o", str(so), str(src), *include_args],
        check=True,
        capture_output=True,
    )
    try:
        lib = ctypes.CDLL(str(so))
        open_fn = lib.frt_model_runtime_open_v1
        open_fn.restype = ctypes.c_int
        open_fn.argtypes = [ctypes.c_char_p, ctypes.POINTER(ctypes.c_void_p)]

        out = ctypes.c_void_p()
        rc = open_fn(b'{"precision":"fp16"}', ctypes.byref(out))
        assert rc == 0
        assert out.value

        prefix = (ctypes.c_uint32 * 2).from_address(out.value)
        assert prefix[0] == 1, "abi_version must be FRT_MODEL_RUNTIME_ABI_VERSION"
        assert prefix[1] >= 8, "struct_size must cover the v1 baseline prefix"

        lib.abi_echo_last_config.restype = ctypes.c_char_p
        assert lib.abi_echo_last_config() == b'{"precision":"fp16"}'
    finally:
        so.unlink(missing_ok=True)
