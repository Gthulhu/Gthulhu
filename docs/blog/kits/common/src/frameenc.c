// SPDX-License-Identifier: Apache-2.0
// Game streaming stand-in: a frame is captured at a fixed rate and encoded in
// software by x264 (the real library) with slice threads, next to helper
// threads of the same process (bg.h).
//
// Frame k is due at start + k * interval; "frame" counts from there until its
// last byte is encoded. A frame that is not done when the next one is due is late.
#include "bg.h"
#include <x264.h>

static void draw(x264_picture_t *p, int w, int h, uint64_t k)
{
	/* A moving texture with some noise: motion to search for and detail to code. */
	uint32_t r = 2463534242u + k;

	for (int y = 0; y < h; y++)
		for (int x = 0; x < w; x++) {
			r ^= r << 13, r ^= r >> 17, r ^= r << 5;
			p->img.plane[0][y * p->img.i_stride[0] + x] = ((x + 3 * k) ^ (y + k)) + (r & 7);
		}
	for (int c = 1; c < 3; c++)
		for (int y = 0; y < h / 2; y++)
			memset(p->img.plane[c] + y * p->img.i_stride[c], 96 + ((y + k) & 63), w / 2);
}

int main(int argc, char **argv)
{
	enum { PICS = 16 };
	double ipu = opt(argc, argv, "--ipu", 0);
	double warm = opt(argc, argv, "--warmup", 10), dur = opt(argc, argv, "--duration", 60);
	double fps = opt(argc, argv, "--fps", 30);
	int w = opt(argc, argv, "--width", 320), h = opt(argc, argv, "--height", 180), nbg, nnal;
	uint64_t interval = 1e9 / fps, nwarm = warm * fps, nmeas = dur * fps, n = 0, late = 0, bytes = 0, start, stop;
	uint64_t *frame_l, *start_l;
	x264_picture_t pic[PICS], out;
	x264_nal_t *nal;
	x264_param_t par;
	x264_t *enc;
	struct bg *b;

	if (ipu <= 0) {
		fprintf(stderr, "usage: frameenc --ipu N [--fps --width --height --enc-threads --bg-threads ...]\n");
		return 2;
	}
	thread_setup("frame-enc"); // x264's threads inherit the name
	x264_param_default_preset(&par, "ultrafast", "zerolatency");
	par.i_width = w;
	par.i_height = h;
	par.i_csp = X264_CSP_I420;
	par.i_fps_num = fps;
	par.i_fps_den = 1;
	par.i_threads = opt(argc, argv, "--enc-threads", 2);
	par.b_sliced_threads = 1;
	par.i_keyint_max = X264_KEYINT_MAX_INFINITE; /* streaming avoids periodic large frames */
	par.rc.i_rc_method = X264_RC_CQP;            /* same work in every run */
	par.rc.i_qp_constant = 28;
	par.i_log_level = X264_LOG_ERROR;
	for (int i = 0; i < PICS; i++) {
		if (x264_picture_alloc(&pic[i], par.i_csp, w, h))
			die("x264_picture_alloc");
		draw(&pic[i], w, h, i);
	}
	if (!(enc = x264_encoder_open(&par)))
		die("x264_encoder_open");
	frame_l = xcalloc(nmeas, 8);
	start_l = xcalloc(nmeas, 8);
	mlockall(MCL_CURRENT | MCL_FUTURE);
	start = start_ns(argc, argv);
	stop = start + (warm + dur) * 1e9;
	b = bg_start(argc, argv, ipu, start + warm * 1e9, stop, &nbg);
	for (uint64_t k = 0; k < nwarm + nmeas; k++) {
		uint64_t due = start + k * interval, s, e;
		x264_picture_t *p = &pic[k % PICS];
		int sz;

		if (mono_ns() < due)
			sleep_until(due);
		s = mono_ns();
		if (s > stop + 5 * NSEC)
			break;
		p->i_pts = k;
		if ((sz = x264_encoder_encode(enc, &nal, &nnal, p, &out)) < 0)
			die("x264_encoder_encode");
		e = mono_ns();
		if (k >= nwarm) {
			bytes += sz;
			start_l[n] = s - due;
			frame_l[n++] = e - due;
			late += e - due > interval;
		}
	}
	printf("{\"expected\":%llu,\"completed\":%llu,\"late_pct\":%.3f,\"bytes\":%llu,", (unsigned long long)nmeas,
	       (unsigned long long)n, 100.0 * (late + nmeas - n) / nmeas, (unsigned long long)bytes);
	json_dist("start", start_l, n);
	printf(",");
	json_dist("frame", frame_l, n);
	printf(",\"helper_units_per_s\":%.3f}\n", bg_join(b, nbg) / dur);
	x264_encoder_close(enc);
	return 0;
}
