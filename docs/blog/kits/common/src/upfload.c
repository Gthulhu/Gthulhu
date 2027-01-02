// SPDX-License-Identifier: Apache-2.0
// Load generator and sink for upffwd. Sends GTP-U at a constant --pps and
// receives the decapsulated packets. Latency is
//     kernel RX timestamp at the sink  -  time just before send()
// so a delay in scheduling the sink thread is NOT counted. A delay in
// scheduling the generator would distort the offered load instead; gen_late
// reports it, and the generator asks for SCHED_FIFO to keep it small.
#include "upf.h"
#include <sched.h>
#include <stdatomic.h>

static int rxfd;
static uint64_t *lat, nrx, nmax, last_seq, reorder;
static _Atomic int stop;

static void *sink(void *arg)
{
	struct inner p;
	char ctl[128];

	(void)arg;
	thread_setup("upf-sink");
	while (!stop) {
		struct iovec iov = { &p, sizeof(p) };
		struct msghdr m = { .msg_iov = &iov, .msg_iovlen = 1, .msg_control = ctl, .msg_controllen = sizeof(ctl) };
		uint64_t ts = 0;

		if (recvmsg(rxfd, &m, 0) < (ssize_t)sizeof(p))
			continue;
		for (struct cmsghdr *c = CMSG_FIRSTHDR(&m); c; c = CMSG_NXTHDR(&m, c))
			if (c->cmsg_level == SOL_SOCKET && c->cmsg_type == SCM_TIMESTAMPNS) {
				struct timespec t;
				memcpy(&t, CMSG_DATA(c), sizeof(t));
				ts = (uint64_t)t.tv_sec * NSEC + t.tv_nsec;
			}
		if (p.seq < last_seq)
			reorder++;
		last_seq = p.seq;
		if (p.measured && ts && nrx < nmax)
			lat[nrx++] = ts > p.tx_ns ? ts - p.tx_ns : 0;
	}
	return NULL;
}

int main(int argc, char **argv)
{
	double pps = opt(argc, argv, "--pps", 5000);
	double warm = opt(argc, argv, "--warmup", 10), dur = opt(argc, argv, "--duration", 60);
	int tx = udp_connect(opt(argc, argv, "--in-port", 2152)), one = 1, fifo;
	struct { struct gtpu g; struct inner p; } __attribute__((packed)) pkt = { 0 };
	struct sched_param sp = { .sched_priority = 10 };
	struct timeval tv = { .tv_usec = 200000 };
	uint64_t iv = 1e9 / pps, nwarm = warm * pps, n = dur * pps, start, sent = 0, *late;
	pthread_t t;

	rxfd = udp_bind(opt(argc, argv, "--out-port", 2153));
	setsockopt(rxfd, SOL_SOCKET, SO_TIMESTAMPNS, &one, sizeof(one));
	setsockopt(rxfd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
	nmax = n + 16;
	lat = xcalloc(nmax, 8);
	late = xcalloc(n, 8);
	mlockall(MCL_CURRENT | MCL_FUTURE);
	if (pthread_create(&t, NULL, sink, NULL))
		die("pthread_create");
	thread_setup("upf-gen");
	fifo = !sched_setscheduler(0, SCHED_FIFO, &sp);
	pkt.g.flags = 0x30; // version 1, GTP
	pkt.g.type = 0xff;
	pkt.g.len = htons(sizeof(pkt.p));
	start = start_ns(argc, argv);
	for (uint64_t k = 0; k < nwarm + n; k++) {
		uint64_t due = start + k * iv, now;

		if (mono_ns() < due)
			sleep_until(due);
		now = mono_ns();
		pkt.g.teid = htonl(k % (SESSIONS - 1) + 1);
		pkt.p.seq = k;
		pkt.p.measured = k >= nwarm;
		if (pkt.p.measured)
			late[k - nwarm] = now - due;
		pkt.p.tx_ns = clock_ns(CLOCK_REALTIME);
		if (send(tx, &pkt, sizeof(pkt), 0) == (ssize_t)sizeof(pkt) && pkt.p.measured)
			sent++;
	}
	usleep(1000000); // drain
	stop = 1;
	pthread_join(t, NULL);
	printf("{\"sent\":%llu,\"received\":%llu,\"loss_pct\":%.4f,\"reordered\":%llu,\"gen_fifo\":%d,",
	       (unsigned long long)sent, (unsigned long long)nrx, sent ? 100.0 * (sent - nrx) / sent : 100.0,
	       (unsigned long long)reorder, fifo);
	json_dist("fwd", lat, nrx);
	printf(",");
	json_dist("gen_late", late, n);
	printf("}\n");
	return 0;
}
