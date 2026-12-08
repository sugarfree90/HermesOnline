/* SPDX-License-Identifier: GPL-2.0-or-later */
#include <math.h>
#include <string.h>
#ifdef __GLIBC__
#include <malloc.h>
#endif
#include "dsp_bridge.h"

/* Noise blanker defaults (Thetis: tau/hang/adv 0.1 ms, backtau 50 ms,
 * threshold 20 * 0.165). */
#define NB_TAU     0.0001
#define NB_HANG    0.0001
#define NB_ADV     0.0001
#define NB_BACKTAU 0.05
#define NB_THRESH  3.3

void dsp_open_rx(int ch, int in_size, int dsp_size, int in_rate, int out_rate) {
	OpenChannel(ch, in_size, dsp_size, in_rate, 48000, out_rate,
	            0 /* RX */, 0 /* off */, 0.010, 0.025, 0.0, 0.010, 1 /* blocking */);
	SetRXABandpassWindow(ch, 1);
	SetRXABandpassRun(ch, 1);
	SetRXAAMDSBMode(ch, 0);
	SetRXAPanelRun(ch, 1);
	SetRXAPanelSelect(ch, 3);
	SetRXAPanelBinaural(ch, 0);
	SetRXAPanelGain1(ch, 1.0);
	create_anbEXT(ch, 0, in_size, (double)in_rate, NB_TAU, NB_HANG, NB_ADV, NB_BACKTAU, NB_THRESH);
	create_nobEXT(ch, 0, 0, in_size, (double)in_rate, NB_TAU, NB_HANG, NB_ADV, NB_BACKTAU, NB_THRESH);
}

void dsp_close_rx(int ch) {
	SetChannelState(ch, 0, 0);
	destroy_anbEXT(ch);
	destroy_nobEXT(ch);
	CloseChannel(ch);
}

void dsp_open_tx(int ch, int in_size, int dsp_size, int in_rate, int out_rate) {
	OpenChannel(ch, in_size, dsp_size, in_rate, 96000, out_rate,
	            1 /* TX */, 0, 0.0, 0.010, 0.0, 0.010, 1);
	SetTXABandpassWindow(ch, 1);
	SetTXAPanelRun(ch, 1);
	SetTXAPanelGain1(ch, 1.0);
	SetTXAPanelSelect(ch, 2); /* mic is in I */
	SetTXAPostGenRun(ch, 0);
	SetTXAALCSt(ch, 1);       /* ALC always on: final protective limiter */
	SetTXAALCAttack(ch, 1);
	SetTXAALCDecay(ch, 10);
	SetTXAALCMaxGain(ch, 0.0);
	SetTXAAMSQRun(ch, 0);
}

void dsp_close_tx(int ch) {
	SetChannelState(ch, 0, 0);
	CloseChannel(ch);
}

/* Turns the TX channel off the way WDSP expects it. SetChannelState starts
 * a down-slew that only advances inside fexchange0, and the flush of the
 * channel's buffers follows the slew. In Thetis another thread keeps
 * feeding the channel meanwhile; here the engine's DSP thread is the only
 * caller of fexchange0, so it feeds silence itself until the slew has run
 * (fexchange0 stops writing out once the channel no longer exchanges), then
 * waits for the flush. SetChannelState(ch, 0, 1) on its own would stall the
 * thread for its 100 ms timeout and leave the buffers as they were: the
 * next transmission would start with the tail of this one. */
void dsp_tx_off(int ch, double *in, int in_size, double *out) {
	int err = 0;
	memset(in, 0, 2 * (size_t)in_size * sizeof(double));
	SetChannelState(ch, 0, 0);
	for (int i = 0; i < 64; i++) {
		out[0] = NAN;
		fexchange0(ch, in, out, &err);
		if (isnan(out[0]))
			break;
	}
	SetChannelState(ch, 0, 1); /* already off: waits for the flush to finish */
}

int dsp_create_analyzer(int disp, int max_fft) {
	int ok = -1;
	XCreateAnalyzer(disp, &ok, max_fft, 1, 1, NULL);
	return ok;
}

void dsp_configure_analyzer(int disp, int in_rate, int bf_size, int fft_size, int npix,
                            int fps, double clip_lo_bins, double clip_hi_bins, int flip, double keep_time) {
	int flp[1] = { flip };
	int overlap = (int)ceil((double)fft_size - (double)in_rate / (double)fps);
	if (overlap < 0) overlap = 0;
	double keep_a = keep_time * in_rate, keep_b = keep_time * fft_size * fps;
	int max_w = fft_size + (int)(keep_a < keep_b ? keep_a : keep_b);
	SetAnalyzer(disp, 2 /* pixouts */, 1 /* LO */, 1 /* complex */, flp, fft_size, bf_size,
	            6 /* Blackman-Harris 7-term */, 14.0, overlap, 0, clip_lo_bins, clip_hi_bins, npix, 1, 0, 0.0, 0.0, max_w);
	ResetPixelBuffers(disp);
}

void dsp_configure_if_analyzer(int disp, int in_rate, int bf_size, int fft_size,
                               int fps, int flip, double keep_time) {
	int flp[1] = { flip };
	int overlap = (int)ceil((double)fft_size - (double)in_rate / (double)fps);
	if (overlap < 0) overlap = 0;
	double keep_a = keep_time * in_rate, keep_b = keep_time * fft_size * fps;
	int max_w = fft_size + (int)(keep_a < keep_b ? keep_a : keep_b);
	SetAnalyzer(disp, 1 /* pixout */, 1 /* LO */, 1 /* complex */, flp, fft_size, bf_size,
	            6 /* Blackman-Harris 7-term */, 14.0, overlap, 0, 0.0, 0.0, fft_size, 1, 0, 0.0, 0.0, max_w);
	dsp_set_display_averaging(disp, 0, 0 /* Peak */, 3 /* Weighted Log */, 0.08, fps);
	ResetPixelBuffers(disp);
}

void dsp_set_display_averaging(int disp, int pixout, int detector, int avmode, double tau_s, int fps) {
	double backmult = tau_s > 0 ? exp(-1.0 / ((double)fps * tau_s)) : 0.0;
	SetDisplayDetectorMode(disp, pixout, detector);
	SetDisplayAverageMode(disp, pixout, avmode);
	SetDisplayAvBackmult(disp, pixout, backmult);
	SetDisplayNumAverage(disp, pixout, 2);
}

void dsp_set_display_tau(int disp, int pixout, double tau_s, int fps) {
	SetDisplayAvBackmult(disp, pixout, tau_s > 0 ? exp(-1.0 / ((double)fps * tau_s)) : 0.0);
}

void dsp_destroy_analyzer(int disp) { DestroyAnalyzer(disp); }

int dsp_process_rx_block(int ch, int disp, int if_disp, const double *iq, int n, double *scratch, double *spec,
                         int nb, int nb2, int spectrum_run, int conj, double *out) {
	int err = 0;
	memcpy(scratch, iq, sizeof(double) * 2 * (size_t)n);
	if (nb) xanbEXT(ch, scratch, scratch);
	if (nb2) xnobEXT(ch, scratch, scratch);
	if (spectrum_run) {
		double *s = scratch;
		if (conj) {
			for (int i = 0; i < n; i++) {
				spec[2 * i] = scratch[2 * i];
				spec[2 * i + 1] = -scratch[2 * i + 1];
			}
			s = spec;
		}
		Spectrum0(1, disp, 0, 0, s);
		if (if_disp >= 0) {
			Spectrum0(1, if_disp, 0, 0, s);
		}
	}
	fexchange0(ch, scratch, out, &err);
	return err;
}

int dsp_process_tx_block(int ch, double *in, double *out) {
	int err = 0;
	fexchange0(ch, in, out, &err);
	return err;
}

int dsp_get_spectrum_frame(int disp, float *pan, float *wf) {
	int f0 = 0, f1 = 0;
	GetPixels(disp, 0, pan, &f0);
	GetPixels(disp, 1, wf, &f1);
	return (f0 ? 1 : 0) | (f1 ? 2 : 0);
}

int dsp_get_if_pixels(int disp, float *bins) {
	int f0 = 0;
	GetPixels(disp, 0, bins, &f0);
	return f0 ? 1 : 0;
}

void dsp_get_ps_disp(int ch, double *x, double *ym, double *yc, double *ys,
                     double *xm_cor, double *ym_cor, double *xa_cor, double *ya_cor,
                     int *nsamps_out, int *cpts_out, double *phs_ref_deg_out) {
	GetPSDisp(ch, x, ym, yc, ys, xm_cor, ym_cor, xa_cor, ya_cor, nsamps_out, cpts_out, phs_ref_deg_out);
}

void dsp_trim_heap(void) {
#ifdef __GLIBC__
	malloc_trim(0);
#endif
}

void dsp_read_meters(int rxch, int txch, double *rx, double *tx) {
	for (int i = 0; i < RXA_METERTYPE_LAST; i++) rx[i] = GetRXAMeter(rxch, i);
	if (txch >= 0)
		for (int i = 0; i < TXA_METERTYPE_LAST; i++) tx[i] = GetTXAMeter(txch, i);
}
