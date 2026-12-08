#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Builds native/build/libwdsp.so (WDSP 2.11 + NR3 RNNoise + NR4 libspecbleach,
# both linked statically into the library; FFTW3 double + single linked
# dynamically).
#
# Usage (from anywhere):   ./native/build-wdsp.sh [Release|Debug]
#
# Requirements (Debian/Ubuntu): cmake build-essential pkg-config libfftw3-dev
#
# FFTW outside the system prefix: export FFTW_ROOT=<prefix containing
# include/fftw3.h and lib/libfftw3{,f}.so>; the WDSP CMakeLists picks it up.
set -euo pipefail

BUILD_TYPE="${1:-Release}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${REPO_ROOT}"

cmake -S native/wdsp -B native/build -DCMAKE_BUILD_TYPE="${BUILD_TYPE}" \
  -DWDSP_WITH_NR3=ON -DWDSP_WITH_NR4=ON
cmake --build native/build --config "${BUILD_TYPE}" --parallel

echo "Built: ${REPO_ROOT}/native/build/libwdsp.so"
