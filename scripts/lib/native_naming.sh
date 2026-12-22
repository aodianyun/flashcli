# Shared native artifact naming: {module}-{FlashRT_ABI}-sm{SM}-cu{CUDA}-{os}-{arch}-py{PY}.{so|pyd}
# Source from build scripts: source "$(dirname "$0")/lib/native_naming.sh"

sanitize_flashrt_abi() {
  local tag="${1:-dev}" commit="${2:-}"
  local out
  # Native artifact tags must stay unambiguous: a version tag containing '-'
  # (e.g. v0.2.0-39-g66b18eb7) collides with the env-key separator. Prefer the
  # immutable short commit whenever it is available.
  if [[ -n "${commit}" && "${commit}" != "unknown" ]]; then
    printf '%s\n' "${commit:0:8}"
    return 0
  fi
  out="$(printf '%s' "${tag}" | sed 's/[^a-zA-Z0-9._-]/-/g; s/^-*//; s/-*$//')"
  if [[ -z "${out}" || ${#out} -gt 40 ]]; then
    out="${commit:0:12}"
    [[ -n "${out}" ]] || out="dev"
  fi
  printf '%s\n' "${out}"
}

canonical_os_name() {
  case "${1:-${OS_NAME:-linux}}" in
    win|win32|windows|mingw*|msys*|cygwin*) printf 'windows\n' ;;
    *) printf '%s\n' "${1:-${OS_NAME:-linux}}" ;;
  esac
}

runtime_env_key() {
  local sm="$1" cuda_tag="$2" os_name="$3" arch="$4" py="$5"
  os_name="$(canonical_os_name "${os_name}")"
  sm="${sm#sm}" sm="${sm#SM}"
  cuda_tag="${cuda_tag#cu}" cuda_tag="${cuda_tag#CU}"
  py="${py#py}" py="${py#PY}"
  printf 'sm%s-cu%s-%s-%s-py%s\n' \
    "${sm}" "${cuda_tag}" "${os_name}" "${arch}" "${py}"
}

native_artifact_tag() {
  local flashrt_abi="$1" sm="$2" cuda_tag="$3" os_name="$4" arch="$5" py="$6"
  os_name="$(canonical_os_name "${os_name}")"
  sm="${sm#sm}" sm="${sm#SM}"
  cuda_tag="${cuda_tag#cu}" cuda_tag="${cuda_tag#CU}"
  py="${py#py}" py="${py#PY}"
  printf '%s-sm%s-cu%s-%s-%s-py%s\n' \
    "${flashrt_abi}" "${sm}" "${cuda_tag}" "${os_name}" "${arch}" "${py}"
}

native_ext_for_os() {
  if [[ "$(canonical_os_name "${1:-${OS_NAME:-linux}}")" == "windows" ]]; then
    printf '.pyd\n'
  else
    printf '.so\n'
  fi
}

native_so_filename() {
  local module_base="$1" tag="$2" os_name="${3:-${OS_NAME:-linux}}"
  printf '%s-%s%s\n' "${module_base}" "${tag}" "$(native_ext_for_os "${os_name}")"
}

native_artifact_filename() {
  local module_base="$1" tag="$2" os_name="${3:-${OS_NAME:-linux}}"
  native_so_filename "${module_base}" "${tag}" "${os_name}"
}

# Pick a CMake/pybind output .so/.pyd for the requested Python ABI (e.g. cpython-311 / cp312-win_amd64).
pick_built_native_so() {
  local src_dir="$1" module_base="$2" py_minor="$3"
  local major="${py_minor:0:1}" minor="${py_minor:1:2}"
  local needle="cpython-${major}${minor}"
  local ext
  ext="$(native_ext_for_os "${OS_NAME:-linux}")"
  if [[ "${ext}" == ".pyd" ]]; then
    needle="${major}${minor}"
  fi
  local -a matches=()
  local m

  shopt -s nullglob
  matches=( "${src_dir}/${module_base}"*"${ext}" )
  shopt -u nullglob
  [[ ${#matches[@]} -gt 0 ]] || return 1

  for m in "${matches[@]}"; do
    if [[ "$(basename "${m}")" == *"${needle}"* ]]; then
      printf '%s\n' "${m}"
      return 0
    fi
  done
  if [[ ${#matches[@]} -eq 1 ]]; then
    printf '[native-stage] ERROR: only one %s*%s in %s but ABI mismatch (need %s, got %s)\n' \
      "${module_base}" "${ext}" "${src_dir}" "${needle}" "$(basename "${matches[0]}")" >&2
    return 1
  fi
  printf '[native-stage] ERROR: %d %s*%s in %s, none match Python %s (%s)\n' \
    "${#matches[@]}" "${module_base}" "${ext}" "${src_dir}" "${py_minor}" "${needle}" >&2
  for m in "${matches[@]}"; do
    printf '  %s\n' "${m}" >&2
  done
  return 1
}

stage_native_module_to_lib() {
  local src_dir="$1" lib_dir="$2" module_base="$3" dest_name="$4" py_minor="$5"
  local picked
  picked="$(pick_built_native_so "${src_dir}" "${module_base}" "${py_minor}")" || return 1
  cp -f "${picked}" "${lib_dir}/${dest_name}"
}

clean_flashrt_shared_native_outputs() {
  local repo_root="$1"
  rm -f \
    "${repo_root}/flash_rt/flash_rt_kernels"*.so \
    "${repo_root}/flash_rt/flash_rt_kernels"*.pyd \
    "${repo_root}/flash_rt/flash_rt_fa2"*.so \
    "${repo_root}/flash_rt/flash_rt_fa2"*.pyd \
    "${repo_root}/flash_rt/flash_rt_fp4"*.so \
    "${repo_root}/flash_rt/flash_rt_fp4"*.pyd \
    "${repo_root}/flash_rt/flash_rt_qwen3_vl_kernels"*.so \
    "${repo_root}/flash_rt/flash_rt_qwen3_vl_kernels"*.pyd
}

snapshot_flashrt_native_to_build_dir() {
  local repo_root="$1" build_dir="$2"
  local out="${build_dir}/native-out"
  mkdir -p "${out}"
  rm -f "${out}"/*.so "${out}"/*.pyd
  shopt -s nullglob
  local f
  for f in \
    "${repo_root}/flash_rt/flash_rt_kernels"*.so \
    "${repo_root}/flash_rt/flash_rt_kernels"*.pyd \
    "${repo_root}/flash_rt/flash_rt_fa2"*.so \
    "${repo_root}/flash_rt/flash_rt_fa2"*.pyd \
    "${repo_root}/flash_rt/flash_rt_fp4"*.so \
    "${repo_root}/flash_rt/flash_rt_fp4"*.pyd \
    "${repo_root}/flash_rt/flash_rt_qwen3_vl_kernels"*.so \
    "${repo_root}/flash_rt/flash_rt_qwen3_vl_kernels"*.pyd; do
    [[ -f "${f}" ]] || continue
    cp -f "${f}" "${out}/"
  done
  shopt -u nullglob
}
