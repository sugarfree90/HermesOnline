// SPDX-License-Identifier: GPL-2.0-or-later

// Package opus is a minimal CGo wrapper around libopus (encoder + decoder,
// float PCM). Only the stable libopus 1.x ABI is used and declared here, so
// the build needs the runtime library (libopus.so.0) but not libopus-dev.
package opus

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdint.h>
#include <stdlib.h>

typedef struct OpusEncoder OpusEncoder;
typedef struct OpusDecoder OpusDecoder;
typedef int32_t opus_int32;

// libopus is loaded with dlopen so only the runtime package (libopus0) is
// needed; the prototypes are the stable libopus 1.x ABI.
static OpusEncoder *(*p_enc_create)(opus_int32, int, int, int *);
static void (*p_enc_destroy)(OpusEncoder *);
static opus_int32 (*p_encode_float)(OpusEncoder *, const float *, int, unsigned char *, opus_int32);
static int (*p_enc_ctl)(OpusEncoder *, int, ...);
static OpusDecoder *(*p_dec_create)(opus_int32, int, int *);
static void (*p_dec_destroy)(OpusDecoder *);
static int (*p_decode_float)(OpusDecoder *, const unsigned char *, opus_int32, float *, int, int);
static const char *(*p_strerror)(int);
static const char *(*p_version)(void);

static int opus_load(void) {
	void *h = dlopen("libopus.so.0", RTLD_NOW | RTLD_LOCAL);
	if (!h) h = dlopen("libopus.so", RTLD_NOW | RTLD_LOCAL);
	if (!h) return -1;
	p_enc_create = dlsym(h, "opus_encoder_create");
	p_enc_destroy = dlsym(h, "opus_encoder_destroy");
	p_encode_float = dlsym(h, "opus_encode_float");
	p_enc_ctl = dlsym(h, "opus_encoder_ctl");
	p_dec_create = dlsym(h, "opus_decoder_create");
	p_dec_destroy = dlsym(h, "opus_decoder_destroy");
	p_decode_float = dlsym(h, "opus_decode_float");
	p_strerror = dlsym(h, "opus_strerror");
	p_version = dlsym(h, "opus_get_version_string");
	if (!p_enc_create || !p_enc_destroy || !p_encode_float || !p_enc_ctl || !p_dec_create ||
	    !p_dec_destroy || !p_decode_float || !p_strerror || !p_version) return -2;
	return 0;
}

static OpusEncoder *opus_encoder_create(opus_int32 fs, int ch, int app, int *err) { return p_enc_create(fs, ch, app, err); }
static void opus_encoder_destroy(OpusEncoder *st) { p_enc_destroy(st); }
static opus_int32 opus_encode_float(OpusEncoder *st, const float *pcm, int fs, unsigned char *d, opus_int32 max) {
	return p_encode_float(st, pcm, fs, d, max);
}
static int enc_ctl_int(OpusEncoder *st, int request, int value) { return p_enc_ctl(st, request, (opus_int32)value); }
static OpusDecoder *opus_decoder_create(opus_int32 fs, int ch, int *err) { return p_dec_create(fs, ch, err); }
static void opus_decoder_destroy(OpusDecoder *st) { p_dec_destroy(st); }
static int opus_decode_float(OpusDecoder *st, const unsigned char *d, opus_int32 len, float *pcm, int fs, int fec) {
	return p_decode_float(st, d, len, pcm, fs, fec);
}
static const char *opus_strerror(int e) { return p_strerror(e); }
static const char *opus_get_version_string(void) { return p_version(); }*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

var (
	loadOnce sync.Once
	loadErr  error
)

// Load loads libopus (done implicitly by the constructors).
func Load() error {
	loadOnce.Do(func() {
		if rc := C.opus_load(); rc != 0 {
			loadErr = fmt.Errorf("opus: cannot load libopus.so.0 (install libopus0): code %d", int(rc))
		}
	})
	return loadErr
}

// Application modes (opus_defines.h).
const (
	AppVoIP     = 2048
	AppAudio    = 2049
	AppLowDelay = 2051
)

// Encoder CTL requests and values (opus_defines.h, stable ABI).
const (
	ctlSetBitrate        = 4002
	ctlSetVBR            = 4006
	ctlSetComplexity     = 4010
	ctlSetInbandFEC      = 4012
	ctlSetPacketLossPerc = 4014
	ctlSetDTX            = 4016
	ctlSetSignal         = 4024
	signalMusic          = 3002
	signalVoice          = 3001
)

// MaxPacket is a safe upper bound for one encoded Opus packet.
const MaxPacket = 1500

// Version returns the libopus version string.
func Version() string {
	if Load() != nil {
		return ""
	}
	return C.GoString(C.opus_get_version_string())
}

func opusErr(code C.int) error {
	return fmt.Errorf("opus: %s", C.GoString(C.opus_strerror(code)))
}

// Encoder encodes float PCM. Not safe for concurrent use.
type Encoder struct {
	st       *C.OpusEncoder
	channels int
}

// NewEncoder creates an encoder (rate 48000, channels 1 or 2).
func NewEncoder(rate, channels, application int) (*Encoder, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	var e C.int
	st := C.opus_encoder_create(C.opus_int32(rate), C.int(channels), C.int(application), &e)
	if e != 0 || st == nil {
		return nil, opusErr(e)
	}
	return &Encoder{st: st, channels: channels}, nil
}

func (e *Encoder) ctl(req, v int) error {
	if rc := C.enc_ctl_int(e.st, C.int(req), C.int(v)); rc != 0 {
		return opusErr(rc)
	}
	return nil
}

// SetBitrate sets the target bitrate in bit/s.
func (e *Encoder) SetBitrate(bps int) error { return e.ctl(ctlSetBitrate, bps) }

// SetDTX enables discontinuous transmission (keep off for radio audio:
// comfort-noise gaps click on CW and weak signals).
func (e *Encoder) SetDTX(on bool) error { return e.ctl(ctlSetDTX, b2i(on)) }

// SetComplexity sets 0..10.
func (e *Encoder) SetComplexity(c int) error { return e.ctl(ctlSetComplexity, c) }

// SetInbandFEC enables in-band forward error correction with the expected
// packet loss percentage.
func (e *Encoder) SetInbandFEC(on bool, lossPerc int) error {
	if err := e.ctl(ctlSetInbandFEC, b2i(on)); err != nil {
		return err
	}
	return e.ctl(ctlSetPacketLossPerc, lossPerc)
}

// SetVBR toggles variable bitrate.
func (e *Encoder) SetVBR(on bool) error { return e.ctl(ctlSetVBR, b2i(on)) }

// SetSignalMusic hints the content type (music keeps the full band and
// does not gate noise; right for receiver audio).
func (e *Encoder) SetSignalMusic(music bool) error {
	if music {
		return e.ctl(ctlSetSignal, signalMusic)
	}
	return e.ctl(ctlSetSignal, signalVoice)
}

// Encode encodes one frame (len(pcm) = frameSize * channels, interleaved)
// into out and returns the packet length.
func (e *Encoder) Encode(pcm []float32, out []byte) (int, error) {
	if len(pcm) == 0 || len(pcm)%e.channels != 0 || len(out) == 0 {
		return 0, errors.New("opus: bad buffer sizes")
	}
	n := C.opus_encode_float(e.st, (*C.float)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)/e.channels),
		(*C.uchar)(unsafe.Pointer(&out[0])), C.opus_int32(len(out)))
	if n < 0 {
		return 0, opusErr(C.int(n))
	}
	return int(n), nil
}

// Close frees the encoder.
func (e *Encoder) Close() {
	if e.st != nil {
		C.opus_encoder_destroy(e.st)
		e.st = nil
	}
}

// Decoder decodes Opus packets into float PCM. Not safe for concurrent use.
type Decoder struct {
	st       *C.OpusDecoder
	channels int
}

// NewDecoder creates a decoder.
func NewDecoder(rate, channels int) (*Decoder, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	var e C.int
	st := C.opus_decoder_create(C.opus_int32(rate), C.int(channels), &e)
	if e != 0 || st == nil {
		return nil, opusErr(e)
	}
	return &Decoder{st: st, channels: channels}, nil
}

// Decode decodes pkt into pcm (capacity = max frame * channels) and returns
// samples per channel. A nil/empty pkt runs packet-loss concealment for
// len(pcm)/channels samples; fec decodes the FEC data of the next packet.
func (d *Decoder) Decode(pkt []byte, pcm []float32, fec bool) (int, error) {
	if len(pcm) < d.channels {
		return 0, errors.New("opus: pcm buffer too small")
	}
	var data *C.uchar
	if len(pkt) > 0 {
		data = (*C.uchar)(unsafe.Pointer(&pkt[0]))
	}
	n := C.opus_decode_float(d.st, data, C.opus_int32(len(pkt)), (*C.float)(unsafe.Pointer(&pcm[0])),
		C.int(len(pcm)/d.channels), C.int(b2i(fec)))
	if n < 0 {
		return 0, opusErr(C.int(n))
	}
	return int(n), nil
}

// Close frees the decoder.
func (d *Decoder) Close() {
	if d.st != nil {
		C.opus_decoder_destroy(d.st)
		d.st = nil
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
