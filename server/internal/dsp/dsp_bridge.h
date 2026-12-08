/* SPDX-License-Identifier: GPL-2.0-or-later
 *
 * dsp_bridge.h — batch entry points between Go and libwdsp.so.
 *
 * Every hot-path call (one RX block, one TX block, one spectrum poll, all
 * meters) is a single CGo transition; per-parameter setters go straight to
 * WDSP from the engine's locked OS thread.
 */
#ifndef HERMES_DSP_BRIDGE_H
#define HERMES_DSP_BRIDGE_H

#include "wdsp.h"

/* Exported by libwdsp.so but not declared in wdsp.h. */
void SetRXAShiftFreq(int channel, double fshift);
void SetRXAShiftRun(int channel, int run);
void ResetPixelBuffers(int disp);

/* Open an RXA channel (type 0) with NB / NB2 instances using the same id. */
void dsp_open_rx(int ch, int in_size, int dsp_size, int in_rate, int out_rate);
void dsp_close_rx(int ch);

/* Open a TXA channel (type 1): mic 48 kHz -> dsp 96 kHz -> IQ out_rate. */
void dsp_open_tx(int ch, int in_size, int dsp_size, int in_rate, int out_rate);
void dsp_close_tx(int ch);

/* Turn the TX channel off: run its down-slew on silence and wait for the
 * flush (the caller is the only one feeding the channel). in holds in_size
 * complex samples (zeroed), out one output block (scratch). */
void dsp_tx_off(int ch, double *in, int in_size, double *out);

/* Create / configure the dual-pixout analyzer (0 = panadapter, 1 = waterfall).
 * clip_frac of the FFT is cut from each edge (CIC roll-off), flip mirrors the
 * frequency axis. Returns 0 on success. */
int dsp_create_analyzer(int disp, int max_fft);
void dsp_configure_analyzer(int disp, int in_rate, int bf_size, int fft_size, int npix,
                            int fps, double clip_lo_bins, double clip_hi_bins, int flip, double keep_time);
void dsp_configure_if_analyzer(int disp, int in_rate, int bf_size, int fft_size,
                               int fps, int flip, double keep_time);
void dsp_set_display_averaging(int disp, int pixout, int detector, int avmode, double tau_s, int fps);
/* Changes only the averaging time constant (0 = no averaging). */
void dsp_set_display_tau(int disp, int pixout, double tau_s, int fps);
void dsp_destroy_analyzer(int disp);

/* One RX block: optional NB / NB2 (in place on a scratch copy), analyzer
 * feed (conjugated if conj) to disp and optional if_disp (>= 0), then
 * fexchange0. iq holds n complex samples (interleaved), scratch and spec
 * must hold 2n doubles, out receives the 48 kHz stereo audio block.
 * Returns the fexchange0 error code. */
int dsp_process_rx_block(int ch, int disp, int if_disp, const double *iq, int n, double *scratch, double *spec,
                         int nb, int nb2, int spectrum_run, int conj, double *out);

/* One TX block: in = mic (interleaved, mic in I), out = TX IQ. */
int dsp_process_tx_block(int ch, double *in, double *out);

/* Poll the analyzer: copies ready pixel rows. Bit 0 = pan ready,
 * bit 1 = waterfall ready. */
int dsp_get_spectrum_frame(int disp, float *pan, float *wf);
int dsp_get_if_pixels(int disp, float *bins);

/* Read every RXA and TXA meter (RXA_METERTYPE_LAST / TXA_METERTYPE_LAST
 * values). txch < 0 skips TXA. */
void dsp_read_meters(int rxch, int txch, double *rx, double *tx);

/* PureSignal linearity & phase display data from WDSP calcc (GetPSDisp). */
void dsp_get_ps_disp(int ch, double *x, double *ym, double *yc, double *ys,
                     double *xm_cor, double *ym_cor, double *xa_cor, double *ya_cor,
                     int *nsamps_out, int *cpts_out, double *phs_ref_deg_out);

/* Return freed native heap (FFTW planning scratch) to the OS. */
void dsp_trim_heap(void);

#endif
