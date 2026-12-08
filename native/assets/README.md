<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# `native/assets` — WDSP / NR3 Runtime Data

Optional runtime data files used by `libwdsp.so` (sourced from the WDSP 2.11 /
RNNoise distributions; see [`THIRD-PARTY-NOTICES.md`](../../THIRD-PARTY-NOTICES.md)).
None of these files is strictly required for `libwdsp.so` to start.

| File | Size | Reader | Lookup Path | Behavior If Absent |
| --- | ---: | --- | --- | --- |
| `zetaHat.bin` | 43,240 B | `emnr.c` → `readZetaHat("zetaHat", ...)` (NR2 *Trained* gain method) | `./zetaHat.bin` relative to process CWD | Falls back to identical 60×60 tables compiled into `zetaHat.c` |
| `calculus` | 929,296 B | `emnr.c` → `fopen("calculus", "rb")` (NR2 241×241 `GG`/`GGS` tables) | `./calculus` relative to process CWD | Falls back to identical tables compiled into `calculus.c` |
| `rnnoise-default.bin` | 1,553,664 B | `rnnr.c` → `RNNRloadModel(path)` (NR3 recurrent neural denoiser) | Explicit file path passed by the Go server (`RNNOISE_MODEL`) | NR3 acts as a clean pass-through (`USE_WEIGHTS_FILE` build without baked-in weights) |

## Notes

- `rnnoise-default.bin` (Xiph RNNoise DNN weights, `BSD-3-Clause`) is loaded explicitly by the Go server at RX channel startup so NR3 works out of the box.
- NNR neural noise-reduction models (Voice / CW Standard & Premium) are compiled directly into `libwdsp.so` (`nnr_model_0..3.c`) and require no external files.
- FFTW Wisdom (`wdspWisdom01`) is generated at runtime (or via `--build-wisdom`) inside `DATA_DIR` (e.g. `/data/`).
